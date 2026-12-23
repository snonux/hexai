// Generic LSP helpers shared across handlers (LLM opts, prompts, text utils, counters).

package lsp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"git.buetow.org/hexai/internal/appconfig"
	"git.buetow.org/hexai/internal/chatrun"
	"git.buetow.org/hexai/internal/llm"
	"git.buetow.org/hexai/internal/llmutils"
	"git.buetow.org/hexai/internal/logging"
	"git.buetow.org/hexai/internal/stats"
	"git.buetow.org/hexai/internal/textutil"
)

type surfaceKind string

const (
	surfaceCompletion surfaceKind = "completion"
	surfaceCodeAction surfaceKind = "code_action"
	surfaceChat       surfaceKind = "chat"
)

type requestSpec struct {
	provider         string
	entry            appconfig.SurfaceConfig
	fallbackModel    string
	fallbackProvider string
	options          []llm.RequestOption
	index            int
}

type requestTargetSpec struct {
	provider string
	model    string
	options  []llm.RequestOption
}

func (r requestSpec) effectiveModel(defaultModel string) string {
	if m := strings.TrimSpace(r.entry.Model); m != "" {
		return m
	}
	if f := strings.TrimSpace(r.fallbackModel); f != "" {
		return f
	}
	return strings.TrimSpace(defaultModel)
}

func (s *Server) buildRequestSpecs(surface surfaceKind) []requestSpec {
	return buildRequestSpecsFrom(s.currentConfig(), surface)
}

// maxTokensFrom returns cfg's completion token limit, defaulting to 500.
func maxTokensFrom(cfg appconfig.App) int {
	if cfg.MaxTokens <= 0 {
		return 500
	}
	return cfg.MaxTokens
}

// buildRequestSpecsFrom builds the request specs of surface from the config
// snapshot cfg.
func buildRequestSpecsFrom(cfg appconfig.App, surface surfaceKind) []requestSpec {
	entries := surfaceConfigsFor(cfg, surface)
	if len(entries) == 0 {
		entries = []appconfig.SurfaceConfig{{Provider: cfg.Provider}}
	}
	maxTokens := maxTokensFrom(cfg)
	specs := make([]requestSpec, 0, len(entries))
	for idx, raw := range entries {
		entry := appconfig.SurfaceConfig{
			Provider:         strings.TrimSpace(raw.Provider),
			Model:            strings.TrimSpace(raw.Model),
			Temperature:      raw.Temperature,
			FallbackProvider: strings.TrimSpace(raw.FallbackProvider),
			FallbackModel:    strings.TrimSpace(raw.FallbackModel),
		}
		provider := entry.Provider
		if provider == "" {
			provider = cfg.Provider
		}
		provider = llmutils.CanonicalProvider(provider)
		fallbackModel := entry.Model
		if fallbackModel == "" {
			fallbackModel = strings.TrimSpace(llmutils.DefaultModelForProvider(cfg, provider))
		}
		fallbackProvider := strings.TrimSpace(raw.FallbackProvider)
		if fallbackProvider != "" {
			fallbackProvider = llmutils.CanonicalProvider(fallbackProvider)
		}
		if fallbackProvider != "" && strings.TrimSpace(raw.FallbackModel) == "" {
			raw.FallbackModel = llmutils.DefaultModelForProvider(cfg, fallbackProvider)
		}
		opts := []llm.RequestOption{llm.WithMaxTokens(maxTokens)}
		if entry.Model != "" {
			opts = append(opts, llm.WithModel(entry.Model))
		}
		if temp, ok := chooseSurfaceTemperature(cfg, entry, provider, fallbackModel); ok {
			opts = append(opts, llm.WithTemperature(temp))
		}
		specs = append(specs, requestSpec{
			provider:         provider,
			entry:            entry,
			fallbackModel:    fallbackModel,
			fallbackProvider: fallbackProvider,
			options:          opts,
			index:            idx,
		})
	}
	return specs
}

func (s *Server) targetSpecs(spec requestSpec) []requestTargetSpec {
	return targetSpecsFrom(s.currentConfig(), spec)
}

// targetSpecsFrom returns the primary and optional fallback target of spec,
// resolved against the config snapshot cfg.
func targetSpecsFrom(cfg appconfig.App, spec requestSpec) []requestTargetSpec {
	primaryModel := spec.effectiveModel("")
	primary := requestTargetSpec{provider: spec.provider, model: primaryModel, options: spec.options}
	targets := []requestTargetSpec{primary}
	if strings.TrimSpace(spec.fallbackProvider) != "" {
		model := strings.TrimSpace(spec.entry.FallbackModel)
		if model == "" {
			model = strings.TrimSpace(spec.fallbackModel)
			if model == primaryModel {
				model = strings.TrimSpace(llmutils.DefaultModelForProvider(cfg, spec.fallbackProvider))
			}
		}
		opts := []llm.RequestOption{llm.WithMaxTokens(maxTokensFrom(cfg))}
		if model != "" {
			opts = append(opts, llm.WithModel(model))
		}
		if temp, ok := chooseSurfaceTemperature(cfg, appconfig.SurfaceConfig{Provider: spec.fallbackProvider, Model: model}, spec.fallbackProvider, model); ok {
			opts = append(opts, llm.WithTemperature(temp))
		}
		targets = append(targets, requestTargetSpec{provider: spec.fallbackProvider, model: model, options: opts})
	}
	return targets
}

func (s *Server) targetsFor(spec requestSpec) []llm.Target {
	return s.targetsForCfg(s.currentConfig(), spec)
}

// targetsForCfg is targetsFor with a config snapshot taken by the caller.
func (s *Server) targetsForCfg(cfg appconfig.App, spec requestSpec) []llm.Target {
	var targets []llm.Target
	for _, target := range targetSpecsFrom(cfg, spec) {
		client := s.clientForTargetCfg(cfg, target.provider, target.model)
		if client != nil {
			targets = append(targets, llm.Target{Name: target.provider, Model: target.model, Client: client, Options: target.options})
		}
	}
	return targets
}

func logFallback(surface surfaceKind, spec requestSpec, target llm.Target, cause string) {
	if strings.TrimSpace(spec.fallbackProvider) != "" && target.Name == spec.fallbackProvider {
		logging.Logf("lsp ", "llm failover surface=%s primary=%s fallback=%s cause=%s", surface, spec.provider, target.Name, cause)
	}
}

// clientForTargetCfg resolves the client for provider/model against cfg.
func (s *Server) clientForTargetCfg(cfg appconfig.App, provider, model string) llm.Client {
	// Tests and embedders may inject a base client directly without applying a
	// complete config. Preserve that injected primary when no provider was set.
	if strings.TrimSpace(cfg.Provider) == "" && strings.TrimSpace(provider) == llmutils.CanonicalProvider(cfg.Provider) {
		if client := s.currentLLMClient(); client != nil {
			return client
		}
	}
	return s.clientFor(requestSpec{provider: provider, entry: appconfig.SurfaceConfig{Model: model}, fallbackModel: model}, cfg, newClientForProvider)
}

func (s *Server) hasLLMTarget(surface surfaceKind) bool {
	cfg := s.currentConfig()
	for _, spec := range buildRequestSpecsFrom(cfg, surface) {
		if len(s.targetsForCfg(cfg, spec)) > 0 {
			return true
		}
	}
	return false
}

func (s *Server) primaryRequestSpec(surface surfaceKind) requestSpec {
	specs := s.buildRequestSpecs(surface)
	if len(specs) == 0 {
		cfg := s.currentConfig()
		provider := llmutils.CanonicalProvider(cfg.Provider)
		fallback := strings.TrimSpace(llmutils.DefaultModelForProvider(cfg, provider))
		return requestSpec{provider: provider, fallbackModel: fallback, options: []llm.RequestOption{llm.WithMaxTokens(s.maxTokens())}}
	}
	return specs[0]
}

// buildRequestSpec is retained for consumers expecting a single-entry helper.
func (s *Server) buildRequestSpec(surface surfaceKind) requestSpec {
	return s.primaryRequestSpec(surface)
}

func surfaceConfigsFor(cfg appconfig.App, surface surfaceKind) []appconfig.SurfaceConfig {
	switch surface {
	case surfaceCompletion:
		return cfg.CompletionConfigs
	case surfaceCodeAction:
		return cfg.CodeActionConfigs
	case surfaceChat:
		return cfg.ChatConfigs
	default:
		return nil
	}
}

// chooseSurfaceTemperature resolves the effective temperature for a surface
// request, delegating GPT-5 override logic to llmutils.ResolveTemperature.
func chooseSurfaceTemperature(cfg appconfig.App, entry appconfig.SurfaceConfig, provider string, fallbackModel string) (float64, bool) {
	effectiveModel := strings.TrimSpace(entry.Model)
	if effectiveModel == "" {
		effectiveModel = strings.TrimSpace(fallbackModel)
	}
	return llmutils.ResolveTemperature(provider, effectiveModel, entry.Temperature, cfg.CodingTemperature)
}

// incSentCounters atomically increments request count and sent bytes.
func (s *Server) incSentCounters(n int) {
	s.llmReqTotal.Add(1)
	s.llmSentBytesTotal.Add(int64(n))
}

// incRecvCounters atomically increments response count and received bytes.
func (s *Server) incRecvCounters(n int) {
	s.llmRespTotal.Add(1)
	s.llmRespBytesTotal.Add(int64(n))
}

// logLLMStats logs local LLM traffic counters and the global stats snapshot.
// Counter reads are atomic so no server-wide lock is needed.
func (s *Server) logLLMStats(model string) {
	provider := ""
	if client := s.currentLLMClient(); client != nil {
		provider = client.Name()
	}
	s.logLLMStatsFor(provider, model)
}

func (s *Server) logLLMStatsFor(provider, model string) {
	reqs := s.llmReqTotal.Load()
	sentTot := s.llmSentBytesTotal.Load()
	recvTot := s.llmRespBytesTotal.Load()
	avgSent := int64(0)
	if reqs > 0 {
		avgSent = sentTot / reqs
	}
	respTotal := s.llmRespTotal.Load()
	avgRecv := int64(0)
	if respTotal > 0 {
		avgRecv = recvTot / respTotal
	}
	mins := time.Since(s.startTime).Minutes()
	if mins <= 0 {
		mins = 0.001
	}
	rpmLocal := float64(reqs) / mins
	sentPerMin := float64(sentTot) / mins
	recvPerMin := float64(recvTot) / mins
	// Log local process counters
	logging.Logf("lsp ", "llm stats (local) reqs=%d avg_sent=%d avg_recv=%d sent_total=%d recv_total=%d rpm=%.2f sent_per_min=%.0f recv_per_min=%.0f", reqs, avgSent, avgRecv, sentTot, recvTot, rpmLocal, sentPerMin, recvPerMin)
	// Global snapshot for tmux status
	snap, err := stats.TakeSnapshot()
	if err == nil {
		if strings.TrimSpace(provider) != "" {
			modelName := strings.TrimSpace(model)
			if modelName == "" {
				modelName = "unknown"
			}
			scopeReqs := snap.ScopeReqs(provider, modelName)
			scopeRPM := snap.ScopeRPM(provider, modelName)
			s.emitGlobalStatus(GlobalStatus{
				Reqs:      snap.Global.Reqs,
				RPM:       snap.RPM,
				Sent:      snap.Global.Sent,
				Recv:      snap.Global.Recv,
				Provider:  provider,
				Model:     modelName,
				ScopeRPM:  scopeRPM,
				ScopeReqs: scopeReqs,
				Window:    snap.Window,
			})
		}
	}
}

// Completion prompt builders and filters
func inParamList(current string, cursor int) bool {
	if !strings.Contains(current, "func ") {
		return false
	}
	open := strings.Index(current, "(")
	close := strings.Index(current, ")")
	return open >= 0 && cursor > open && (close == -1 || cursor <= close)
}

// renderTemplate performs simple {{var}} replacement in a template string.
func renderTemplate(t string, vars map[string]string) string { return textutil.RenderTemplate(t, vars) }

// computeTextEditAndFilter builds the completion TextEdit for cleaned, the text
// to insert at the cursor. The edit replaces the already-typed word (or, inside
// a parameter list, the typed parameters) and re-inserts it in front of
// cleaned, so the client can filter by what was typed while accepting the
// item yields typed text + completion. Post-processing strips any typed
// prefix the model repeated, so cleaned never contains it already.
func computeTextEditAndFilter(cleaned string, inParams bool, current string, p CompletionParams) (*TextEdit, string) {
	startByte, cursorByte := completionEditSpan(inParams, current, p)
	typed := current[startByte:cursorByte]
	start := Position{Line: p.Position.Line, Character: byteOffsetToUTF16(current, startByte)}
	end := Position{Line: p.Position.Line, Character: byteOffsetToUTF16(current, cursorByte)}
	te := &TextEdit{Range: Range{Start: start, End: end}, NewText: joinTyped(typed, cleaned)}
	return te, strings.TrimLeft(typed, " \t")
}

// completionEditSpan returns the byte span on current replaced by a
// completion: from the start of the typed word (or just after "(" inside a
// parameter list) up to the cursor.
func completionEditSpan(inParams bool, current string, p CompletionParams) (startByte, cursorByte int) {
	cursorByte = utf16OffsetToByteOffset(current, p.Position.Character)
	startByte = computeWordStart(current, cursorByte)
	if inParams {
		open, closeIdx := strings.Index(current, "("), strings.Index(current, ")")
		if open >= 0 && open < cursorByte && (closeIdx < open || cursorByte <= closeIdx) {
			startByte = open + 1
		}
	}
	return startByte, cursorByte
}

// joinTyped prepends the typed text to the completion, separating them with a
// single space after typed whitespace or a comma (e.g. "a int," + "b int").
func joinTyped(typed, cleaned string) string {
	trimmed := strings.TrimRight(typed, " \t")
	if trimmed == "" {
		return typed + cleaned
	}
	if trimmed != typed || strings.HasSuffix(trimmed, ",") {
		return trimmed + " " + strings.TrimLeft(cleaned, " \t")
	}
	return typed + cleaned
}

func computeWordStart(current string, at int) int {
	if at > len(current) {
		at = len(current)
	}
	for at > 0 {
		ch := current[at-1]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			at--
			continue
		}
		break
	}
	return at
}

func isIdentChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_'
}

// chatWithStats wraps the LLM request to increment counters and emit a tmux
// heartbeat. The byte counting and the actual LLM invocation are delegated to
// the shared chatrun package so the LSP stays in lock-step with the CLI and
// code-action surfaces; the debounce/throttle gating, in-memory counters and
// stats-error logging remain here because they are LSP-specific.
func (s *Server) chatWithStats(ctx context.Context, surface surfaceKind, spec requestSpec, msgs []llm.Message) (string, error) {
	sent := chatrun.SentBytes(msgs)
	s.incSentCounters(sent)
	// Debounce/throttle if configured (reuse completion gates). Code actions
	// are invoked explicitly, so they skip the typing debounce.
	if surface != surfaceCodeAction {
		s.completionSvc().waitForDebounce(ctx)
	}
	if !s.waitForThrottle(ctx) {
		return "", context.Canceled
	}
	// Resolve the client for this surface/spec.
	targets := s.targetsFor(spec)
	if len(targets) == 0 {
		return "", s.unavailableClientError(spec)
	}
	// chatWithStats never streams to a writer; pass nil out. Invoke prefers
	// streaming providers but collects the full text either way.
	result, err := llm.Chat(ctx, targets, msgs, spec.options...)
	if err != nil {
		s.logLLMStats(spec.effectiveModel(""))
		return "", err
	}
	txt := result.Text
	client, modelUsed := result.Target.Client, result.Target.Model
	logFallback(surface, spec, result.Target, "route-fallback")
	providerName := result.Target.Name
	if providerName == "" {
		providerName = client.Name()
	}
	if modelUsed == "" {
		modelUsed = client.DefaultModel()
	}
	s.incRecvCounters(len(txt))
	// Update global stats cache; log but don't fail on stats errors.
	if err := stats.Update(ctx, providerName, modelUsed, sent, len(txt)); err != nil {
		logging.Logf("lsp ", "stats update error: %v", err)
	}
	s.logLLMStatsFor(providerName, modelUsed)
	return txt, nil
}

// unavailableClientError builds the descriptive error returned when no LLM
// client could be resolved for spec, naming the configured provider when known.
func (s *Server) unavailableClientError(spec requestSpec) error {
	provider := strings.TrimSpace(spec.provider)
	if provider == "" {
		provider = strings.TrimSpace(s.currentConfig().Provider)
	}
	if provider == "" {
		return fmt.Errorf("llm client unavailable; check the configured provider and required API key")
	}
	return fmt.Errorf("llm client unavailable for provider %q; check the configured provider and required API key", provider)
}

func leadingIndent(line string) string {
	i := 0
	for i < len(line) {
		if line[i] == ' ' || line[i] == '\t' {
			i++
			continue
		}
		break
	}
	if i == 0 {
		return ""
	}
	return line[:i]
}

func applyIndent(indent, suggestion string) string {
	if indent == "" || suggestion == "" {
		return suggestion
	}
	lines := splitLines(suggestion)
	for i, ln := range lines {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		if strings.HasPrefix(ln, indent) {
			continue
		}
		lines[i] = indent + ln
	}
	return strings.Join(lines, "\n")
}

// --- general string utilities ---

// stripDuplicateAssignmentPrefix removes a duplicated assignment prefix from the suggestion.
func stripDuplicateAssignmentPrefix(prefixBeforeCursor, suggestion string) string {
	s2 := strings.TrimLeft(suggestion, " \t")
	// Prefer := if present at end of prefix
	if idx := strings.LastIndex(prefixBeforeCursor, ":="); idx >= 0 && idx+2 <= len(prefixBeforeCursor) {
		tail := prefixBeforeCursor[idx+2:]
		if strings.TrimSpace(tail) == "" {
			start := idx - 1
			for start >= 0 && (isIdentChar(prefixBeforeCursor[start]) || prefixBeforeCursor[start] == ' ' || prefixBeforeCursor[start] == '\t') {
				start--
			}
			start++
			seg := strings.TrimRight(prefixBeforeCursor[start:idx+2], " \t")
			if strings.HasPrefix(s2, seg) {
				return strings.TrimLeft(s2[len(seg):], " \t")
			}
		}
	}
	// Fallback to plain '=' if present
	if idx := strings.LastIndex(prefixBeforeCursor, "="); idx >= 0 {
		if idx <= 0 || prefixBeforeCursor[idx-1] != ':' { // not :=
			tail := prefixBeforeCursor[idx+1:]
			if strings.TrimSpace(tail) == "" {
				start := idx - 1
				for start >= 0 && (isIdentChar(prefixBeforeCursor[start]) || prefixBeforeCursor[start] == ' ' || prefixBeforeCursor[start] == '\t') {
					start--
				}
				start++
				seg := strings.TrimRight(prefixBeforeCursor[start:idx+1], " \t")
				if strings.HasPrefix(s2, seg) {
					return strings.TrimLeft(s2[len(seg):], " \t")
				}
			}
		}
	}
	return suggestion
}

// stripDuplicateGeneralPrefix removes any already-typed prefix that the model repeated.
func stripDuplicateGeneralPrefix(prefixBeforeCursor, suggestion string) string {
	if suggestion == "" {
		return suggestion
	}
	s := strings.TrimLeft(suggestion, " \t")
	p := strings.TrimRight(prefixBeforeCursor, " \t")
	if p != "" && strings.HasPrefix(s, p) {
		return strings.TrimLeft(s[len(p):], " \t")
	}
	for k := len(p) - 1; k > 0; k-- {
		if !isIdentBoundary(p[k-1]) {
			continue
		}
		suf := strings.TrimLeft(p[k:], " \t")
		if suf == "" {
			continue
		}
		if strings.HasPrefix(s, suf) {
			return strings.TrimLeft(s[len(suf):], " \t")
		}
	}
	return suggestion
}

func isIdentBoundary(ch byte) bool {
	return !isIdentChar(ch)
}

// stripCodeFences removes surrounding Markdown code fences from a model response.
func stripCodeFences(s string) string { return textutil.StripCodeFences(s) }

// stripInlineCodeSpan returns the contents of the first inline backtick code span if present.
func stripInlineCodeSpan(s string) string {
	t := strings.TrimSpace(s)
	if t == "" {
		return t
	}
	i := strings.IndexByte(t, '`')
	if i < 0 {
		return t
	}
	jrel := strings.IndexByte(t[i+1:], '`')
	if jrel < 0 {
		return t
	}
	j := i + 1 + jrel
	return t[i+1 : j]
}

// labelForCompletion picks a short, readable label for the completion list.
func labelForCompletion(cleaned, filter string) string {
	label := trimLen(firstLine(cleaned))
	if filter != "" && !strings.HasPrefix(strings.ToLower(label), strings.ToLower(filter)) {
		return filter
	}
	return label
}

// extractRangeText returns the exact text within the given document range.
// It performs bounds checks on line indices and character offsets, returning
// an empty string when the range is invalid (e.g. negative lines, out-of-bounds
// lines, or an empty document).
func extractRangeText(d *document, r Range) string {
	if d == nil || len(d.lines) == 0 {
		return ""
	}
	// Clamp line indices to valid bounds.
	if r.Start.Line < 0 || r.End.Line < 0 || r.Start.Line >= len(d.lines) {
		return ""
	}
	if r.End.Line >= len(d.lines) {
		r.End.Line = len(d.lines) - 1
		r.End.Character = 1 << 30
	}
	if r.Start.Line > r.End.Line {
		return ""
	}
	// LSP characters are UTF-16 code units; slice by byte offsets.
	r.Start.Character = utf16OffsetToByteOffset(d.lines[r.Start.Line], r.Start.Character)
	r.End.Character = utf16OffsetToByteOffset(d.lines[r.End.Line], r.End.Character)

	if r.Start.Line == r.End.Line {
		return extractSingleLineRange(d.lines[r.Start.Line], r)
	}
	return extractMultiLineRange(d.lines, r)
}

// extractSingleLineRange handles the case where start and end are on the same line.
// Character offsets are clamped to the line length.
func extractSingleLineRange(line string, r Range) string {
	if r.Start.Character < 0 {
		r.Start.Character = 0
	}
	if r.End.Character > len(line) {
		r.End.Character = len(line)
	}
	if r.Start.Character > r.End.Character {
		return ""
	}
	return line[r.Start.Character:r.End.Character]
}

// extractMultiLineRange handles ranges spanning multiple lines, clamping
// character offsets on the first and last lines.
func extractMultiLineRange(lines []string, r Range) string {
	var b strings.Builder
	// first line
	first := lines[r.Start.Line]
	if r.Start.Character < 0 {
		r.Start.Character = 0
	}
	if r.Start.Character > len(first) {
		r.Start.Character = len(first)
	}
	b.WriteString(first[r.Start.Character:])
	b.WriteString("\n")
	// middle lines
	for i := r.Start.Line + 1; i < r.End.Line; i++ {
		b.WriteString(lines[i])
		if i+1 <= r.End.Line {
			b.WriteString("\n")
		}
	}
	// last line
	last := lines[r.End.Line]
	if r.End.Character < 0 {
		r.End.Character = 0
	}
	if r.End.Character > len(last) {
		r.End.Character = len(last)
	}
	b.WriteString(last[:r.End.Character])
	return b.String()
}
