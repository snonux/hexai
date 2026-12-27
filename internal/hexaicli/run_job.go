package hexaicli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"git.buetow.org/hexai/internal/appconfig"
	"git.buetow.org/hexai/internal/chatrun"
	"git.buetow.org/hexai/internal/llm"
	"git.buetow.org/hexai/internal/llmutils"
	"git.buetow.org/hexai/internal/logging"
	"git.buetow.org/hexai/internal/stats"
)

// cliTargetPlan is one provider target (primary or fallback) of a CLI job,
// resolved against the configuration. It is the single source for both the
// LLM target that is built and the cache key under which its answer lives,
// so cache stores and lookups always agree.
type cliTargetPlan struct {
	provider string        // configured provider or profile name
	cfg      appconfig.App // config derived for this target
	req      requestArgs
}

// cliTargetPlans returns the primary target of job followed by its fallback,
// when one is configured.
func cliTargetPlans(job cliJob) []cliTargetPlan {
	entries := []appconfig.SurfaceConfig{job.entry}
	if fallback := strings.TrimSpace(job.entry.FallbackProvider); fallback != "" {
		entries = append(entries, appconfig.SurfaceConfig{Provider: fallback, Model: strings.TrimSpace(job.entry.FallbackModel), Temperature: job.entry.Temperature})
	}
	plans := make([]cliTargetPlan, 0, len(entries))
	for _, entry := range entries {
		provider := strings.TrimSpace(entry.Provider)
		if provider == "" {
			provider = strings.TrimSpace(job.cfg.Provider)
		}
		derived := llmutils.ConfigForProvider(job.cfg, provider, entry.Model)
		plans = append(plans, cliTargetPlan{provider: provider, cfg: derived, req: buildCLIRequest(entry, provider, derived)})
	}
	return plans
}

// providerType is the canonical provider type that serves the plan.
func (p cliTargetPlan) providerType() string { return p.cfg.Provider }

// cacheKey identifies the upstream that answers this plan: the canonical
// provider type plus its resolved base URL, so two profiles of the same type
// pointing at different hosts never share cached answers.
func (p cliTargetPlan) cacheKey(msgs []llm.Message) cliResponseCacheKey {
	key := newCLIResponseCacheKey(p.providerType(), p.req.model, p.req, msgs)
	key.BaseURL = llmutils.ProviderBaseURL(p.cfg, p.providerType())
	return key
}

// cliLabelOnce returns a function that prints the provider label to w at
// most once, no matter how often or from which path it is called.
func cliLabelOnce(w io.Writer) func(provider, model string) {
	var once sync.Once
	return func(provider, model string) {
		once.Do(func() { printProviderLabel(w, provider, model) })
	}
}

func runSingleCLIJob(ctx context.Context, job cliJob, msgs []llm.Message, stdout io.Writer, streamOutput bool, clientFactory cliClientFactory, statusSink cliStatusSink) *cliJobResult {
	jobMsgs := append([]llm.Message(nil), msgs...)
	plans := cliTargetPlans(job)
	var outBuf bytes.Buffer
	out := io.Writer(&outBuf)
	if streamOutput {
		out = stdout
	}
	if res := cachedCLIJobResult(ctx, job, plans, jobMsgs, out); res != nil {
		return res
	}
	if streamOutput {
		out = io.MultiWriter(stdout, &outBuf)
	}
	return runCLITargets(ctx, job, plans, jobMsgs, out, &outBuf, clientFactory, statusSink)
}

// runCLITargets builds the job's targets and streams the answer from the
// first one that responds, caching it under that target's identity.
func runCLITargets(ctx context.Context, job cliJob, plans []cliTargetPlan, msgs []llm.Message, out io.Writer, outBuf *bytes.Buffer, clientFactory cliClientFactory, statusSink cliStatusSink) *cliJobResult {
	var errBuf bytes.Buffer
	targets, err := buildCLIChatTargets(plans, clientFactory)
	if err == nil {
		notifyCLIStart(statusSink, targets[0])
		var onStart func(llm.Target)
		if job.announce != nil {
			onStart = func(t llm.Target) { job.announce(t.Name, cliTargetModel(t)) }
		}
		var target llm.Target
		target, err = runCLIWithFailover(ctx, targets, msgs, onStart, out)
		if err == nil {
			model := cliTargetModel(target)
			if idx, convErr := strconv.Atoi(target.ID); convErr == nil && idx >= 0 && idx < len(plans) {
				storeCLIResponseCache(ctx, plans[idx].cacheKey(msgs), outBuf.String())
			}
			finishCLIStatus(ctx, statusSink, target, model, msgs, outBuf.String(), &errBuf)
			return &cliJobResult{provider: target.Name, model: model, output: outBuf.String(), summary: errBuf.String()}
		}
	}
	if job.announce != nil {
		job.announce(job.provider, job.req.model)
	}
	return &cliJobResult{provider: job.provider, model: job.req.model, output: outBuf.String(), summary: errBuf.String(), err: err}
}

func cliTargetModel(target llm.Target) string {
	if model := strings.TrimSpace(target.Model); model != "" {
		return model
	}
	return target.Client.DefaultModel()
}

func notifyCLIStart(statusSink cliStatusSink, target llm.Target) {
	if statusSink != nil {
		_ = statusSink.SetLLMStart(target.Name, cliTargetModel(target))
	}
}

func finishCLIStatus(ctx context.Context, statusSink cliStatusSink, target llm.Target, model string, msgs []llm.Message, output string, errw io.Writer) {
	if statusSink != nil {
		_ = statusSink.SetLLMStart(target.Name, model)
	}
	snapshot := writeCLIChatSummary(ctx, target, model, msgs, output, errw)
	if statusSink != nil {
		_ = statusSink.SetGlobal(snapshot, target.Name, model, snapshot.ScopeRPM(target.Name, model), snapshot.ScopeReqs(target.Name, model))
	}
}

func buildCLIChatTargets(plans []cliTargetPlan, factory cliClientFactory) ([]llm.Target, error) {
	targets := make([]llm.Target, 0, len(plans))
	var failures []string
	for i, plan := range plans {
		client, err := factory(plan.cfg)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", plan.provider, err))
			continue
		}
		name := strings.TrimSpace(client.Name())
		if name == "" {
			name = plan.provider
		}
		targets = append(targets, llm.Target{ID: strconv.Itoa(i), Name: name, Model: plan.req.model, Client: client, Options: plan.req.options})
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("llm: no CLI targets available: %s", strings.Join(failures, "; "))
	}
	return targets, nil
}

// runCLIWithFailover streams the answer to out as it arrives. llm.Stream only
// holds back leading whitespace, so failover stays clean without buffering
// the whole response.
func runCLIWithFailover(ctx context.Context, targets []llm.Target, msgs []llm.Message, onStart func(llm.Target), out io.Writer) (llm.Target, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var writeErr error
	target, err := llm.StreamNotify(ctx, targets, msgs, onStart, func(delta string) {
		if writeErr == nil {
			if _, writeErr = io.WriteString(out, delta); writeErr != nil {
				cancel()
			}
		}
	})
	if writeErr != nil {
		return target, writeErr
	}
	return target, err
}

func writeCLIChatSummary(ctx context.Context, target llm.Target, model string, msgs []llm.Message, output string, errw io.Writer) stats.Snapshot {
	sent, recv := chatrun.Account(ctx, target.Name, model, msgs, output)
	snapshot, err := stats.TakeSnapshot()
	if err != nil {
		return stats.Snapshot{}
	}
	_, _ = fmt.Fprintf(errw, logging.AnsiBase+"done provider=%s model=%s in_bytes=%d out_bytes=%d | global Σ reqs=%d rpm=%.2f"+logging.AnsiReset+"\n", target.Name, model, sent, recv, snapshot.Global.Reqs, snapshot.RPM)
	return snapshot
}

// cachedCLIJobResult returns a cached answer from any of the job's targets,
// writing it to out, or nil when nothing valid is cached.
func cachedCLIJobResult(ctx context.Context, job cliJob, plans []cliTargetPlan, msgs []llm.Message, out io.Writer) *cliJobResult {
	for _, plan := range plans {
		output, age, ok := lookupCLIResponseCache(ctx, plan.cacheKey(msgs))
		if !ok {
			continue
		}
		provider, model := plan.providerType(), plan.req.model
		if job.announce != nil {
			job.announce(provider, model)
		}
		if err := writeCachedCLIJobOutput(output, out, nil, job.index, true); err != nil {
			return &cliJobResult{provider: provider, model: model, err: err}
		}
		return &cliJobResult{provider: provider, model: model, output: output, summary: cacheHitSummary(provider, model, age)}
	}
	return nil
}
