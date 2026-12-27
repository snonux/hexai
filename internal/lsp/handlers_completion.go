// Completion request handling for the LSP server. These are methods on
// completionService (the extracted code-completion subsystem), which owns the
// cache/throttle state and reaches back into Server (via cs.srv, aliased to s)
// for shared infrastructure such as LLM clients, document access and stats.

package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"git.buetow.org/hexai/internal/appconfig"
	"git.buetow.org/hexai/internal/chatrun"
	"git.buetow.org/hexai/internal/llm"
	"git.buetow.org/hexai/internal/llmutils"
	"git.buetow.org/hexai/internal/logging"
	"git.buetow.org/hexai/internal/stats"
)

type completionPlan struct {
	params       CompletionParams
	above        string
	current      string
	below        string
	funcCtx      string
	docStr       string
	hasExtra     bool
	extraText    string
	inlinePrompt bool
	inParams     bool
	manualInvoke bool
	cacheKey     string
	// skipRemovals leaves inline prompt marker removal out of the items'
	// edits (see withoutPromptRemovals).
	skipRemovals bool
}

type completionJobResult struct {
	items []CompletionItem
	ok    bool
}

func (cs *completionService) handleCompletion(req Request) {
	s := cs.srv
	if s.completionDisabled() {
		s.reply(req.ID, CompletionList{IsIncomplete: false, Items: nil}, nil)
		return
	}
	var p CompletionParams
	var docStr string
	if err := json.Unmarshal(req.Params, &p); err == nil {
		// Skip completion for gitignored / extra-pattern-ignored files
		if ignored, reason := s.isFileIgnored(p.TextDocument.URI); ignored {
			logging.Logf("lsp ", "completion skipped: file ignored (%s) uri=%s", reason, p.TextDocument.URI)
			if s.ignoreLSPNotifyEnabled() {
				s.reply(req.ID, CompletionList{IsIncomplete: false, Items: []CompletionItem{
					{Label: "[hexai] file ignored", Detail: reason},
				}}, nil)
			} else {
				s.reply(req.ID, CompletionList{IsIncomplete: false, Items: nil}, nil)
			}
			return
		}
		// Log trigger information for every completion request from client
		tk, tch := extractTriggerInfo(p)
		logging.Logf("lsp ", "completion trigger kind=%d char=%q uri=%s line=%d char=%d",
			tk, tch, p.TextDocument.URI, p.Position.Line, p.Position.Character)
		above, current, below, funcCtx := s.lineContext(p.TextDocument.URI, p.Position)
		docStr = cs.buildDocString(p, above, current, below, funcCtx)
		if s.logContextEnabled() {
			cs.logCompletionContext(p, above, current, below, funcCtx)
		}
		if s.hasLLMTarget(surfaceCompletion) {
			s.reply(req.ID, cs.completeWithLLM(p, above, current, below, funcCtx, docStr), nil)
			return
		}
	}
	s.reply(req.ID, CompletionList{IsIncomplete: false, Items: []CompletionItem{}}, nil)
}

// completeWithLLM runs an LLM completion for p. A newer completion request
// for the same document cancels this one; the client has moved on by then, so
// it gets an empty incomplete list and asks again.
func (cs *completionService) completeWithLLM(p CompletionParams, above, current, below, funcCtx, docStr string) CompletionList {
	s := cs.srv
	if cs.inlinePromptHandled(p.TextDocument.URI, current) {
		// The inline prompt on this line is already being answered via
		// didChange; another LLM call would only offer a duplicate.
		logging.Logf("lsp ", "completion skip=inline-prompt-in-flight line=%d", p.Position.Line)
		return CompletionList{IsIncomplete: false, Items: []CompletionItem{}}
	}
	newFunc := s.isDefiningNewFunction(p.TextDocument.URI, p.Position)
	extra, has := s.buildAdditionalContext(newFunc, p.TextDocument.URI, p.Position)
	ctx, done := cs.beginCompletion(p.TextDocument.URI)
	items, ok, incomplete := cs.tryLLMCompletionIn(ctx, p, above, current, below, funcCtx, docStr, has, extra)
	superseded := ctx.Err() != nil && s.baseContext().Err() == nil
	done(ok && incomplete)
	switch {
	case ok:
		return CompletionList{IsIncomplete: incomplete, Items: items}
	case superseded:
		return CompletionList{IsIncomplete: true, Items: []CompletionItem{}}
	default:
		return CompletionList{IsIncomplete: false, Items: []CompletionItem{}}
	}
}

// extractTriggerInfo returns the LSP completion TriggerKind and TriggerCharacter
// if provided by the client; when absent it returns zeros.
func extractTriggerInfo(p CompletionParams) (kind int, ch string) {
	if p.Context == nil {
		return 0, ""
	}
	var ctx struct {
		TriggerKind      int    `json:"triggerKind"`
		TriggerCharacter string `json:"triggerCharacter,omitempty"`
	}
	if raw, ok := p.Context.(json.RawMessage); ok {
		if err := json.Unmarshal(raw, &ctx); err != nil {
			logging.Logf("lsp ", "extractTriggerInfo: unmarshal raw context: %v", err)
		}
	} else {
		b, err := json.Marshal(p.Context)
		if err != nil {
			logging.Logf("lsp ", "extractTriggerInfo: marshal context: %v", err)
		} else if err := json.Unmarshal(b, &ctx); err != nil {
			logging.Logf("lsp ", "extractTriggerInfo: unmarshal context: %v", err)
		}
	}
	return ctx.TriggerKind, ctx.TriggerCharacter
}

// --- completion helpers ---

func (cs *completionService) buildDocString(p CompletionParams, above, current, below, funcCtx string) string {
	return fmt.Sprintf("file: %s\nline: %d\nabove: %s\ncurrent: %s\nbelow: %s\nfunction: %s",
		p.TextDocument.URI, p.Position.Line, trimLen(above), trimLen(current), trimLen(below), trimLen(funcCtx))
}

func (cs *completionService) logCompletionContext(p CompletionParams, above, current, below, funcCtx string) {
	logging.Logf("lsp ", "completion ctx uri=%s line=%d char=%d above=%q current=%q below=%q function=%q",
		p.TextDocument.URI, p.Position.Line, p.Position.Character, trimLen(above), trimLen(current), trimLen(below), trimLen(funcCtx))
}

func (cs *completionService) tryLLMCompletion(p CompletionParams, above, current, below, funcCtx, docStr string, hasExtra bool, extraText string) ([]CompletionItem, bool, bool) {
	return cs.tryLLMCompletionIn(cs.srv.baseContext(), p, above, current, below, funcCtx, docStr, hasExtra, extraText)
}

// tryLLMCompletionIn is tryLLMCompletion bound to parent, so the caller can
// abandon the request (e.g. when a newer completion request supersedes it).
func (cs *completionService) tryLLMCompletionIn(parent context.Context, p CompletionParams, above, current, below, funcCtx, docStr string, hasExtra bool, extraText string) ([]CompletionItem, bool, bool) {
	s := cs.srv
	ctx, cancel := context.WithTimeout(parent, completionRequestTimeout)
	var cancelOnce sync.Once
	end := func() { cancelOnce.Do(cancel) }

	plan, items, handled := cs.prepareCompletionPlan(p, above, current, below, funcCtx, docStr, hasExtra, extraText, promptRemovalsSkipped(parent))
	if handled {
		end()
		return items, true, false
	}
	specs := s.buildRequestSpecs(surfaceCompletion)
	if len(specs) == 0 {
		end()
		return nil, false, false
	}
	results, started, ok := cs.startCompletionJobs(ctx, plan, specs)
	if !ok || started == 0 {
		end()
		return nil, false, false
	}

	if started == 1 {
		items, ok := readSingleCompletionResult(results)
		if !ok {
			end()
			return nil, false, false
		}
		end()
		return items, true, false
	}

	if s.completionWaitAll() {
		combined := collectCompletionResults(results)
		end()
		if len(combined) == 0 {
			return nil, false, false
		}
		return combined, true, false
	}

	firstItems, ok := cs.firstCompletionAndStore(results, plan.cacheKey, end)
	if !ok {
		end()
		return nil, false, false
	}
	return firstItems, true, true
}

func (cs *completionService) startCompletionJobs(ctx context.Context, plan completionPlan, specs []requestSpec) (<-chan completionJobResult, int, bool) {
	s := cs.srv
	results := make(chan completionJobResult, len(specs))
	cs.waitForDebounce(ctx)
	if !s.waitForThrottle(ctx) {
		close(results)
		return results, 0, false
	}
	var wg sync.WaitGroup
	started := 0
	for _, spec := range specs {
		spec := spec
		targets := s.targetsFor(spec)
		if len(targets) == 0 {
			continue
		}
		client := targets[0].Client
		started++
		wg.Add(1)
		go func(spec requestSpec, client llm.Client) {
			defer wg.Done()
			items, ok := cs.runCompletionForSpec(ctx, plan, spec, client)
			results <- completionJobResult{items: items, ok: ok}
		}(spec, client)
	}
	if started == 0 {
		close(results)
		return results, 0, true
	}
	go func() {
		wg.Wait()
		close(results)
	}()
	return results, started, true
}

func readSingleCompletionResult(results <-chan completionJobResult) ([]CompletionItem, bool) {
	res, ok := <-results
	if !ok || !res.ok || len(res.items) == 0 {
		return nil, false
	}
	return res.items, true
}

func collectCompletionResults(results <-chan completionJobResult) []CompletionItem {
	combined := make([]CompletionItem, 0)
	for res := range results {
		if !res.ok || len(res.items) == 0 {
			continue
		}
		combined = append(combined, res.items...)
	}
	return combined
}

func (cs *completionService) firstCompletionAndStore(results <-chan completionJobResult, cacheKey string, end func()) ([]CompletionItem, bool) {
	s := cs.srv
	firstCh := make(chan []CompletionItem, 1)
	// Track this goroutine in inflight so Run's deferred Wait() catches it
	// and prevents use-after-close writes on shutdown.
	s.inflight.Add(1)
	go func() {
		defer s.inflight.Done()
		cs.collectFirstCompletion(results, cacheKey, firstCh, end)
	}()
	firstItems, ok := <-firstCh
	if !ok || len(firstItems) == 0 {
		return nil, false
	}
	return firstItems, true
}

func (cs *completionService) collectFirstCompletion(results <-chan completionJobResult, cacheKey string, firstCh chan<- []CompletionItem, end func()) {
	s := cs.srv
	defer end()
	combined := make([]CompletionItem, 0)
	firstSent := false
	for res := range results {
		if !res.ok || len(res.items) == 0 {
			continue
		}
		combined = append(combined, res.items...)
		if !firstSent {
			first := make([]CompletionItem, len(res.items))
			copy(first, res.items)
			firstCh <- first
			firstSent = true
		}
	}
	if firstSent {
		s.storePendingCompletion(cacheKey, combined)
	}
	close(firstCh)
}

func (cs *completionService) prepareCompletionPlan(p CompletionParams, above, current, below, funcCtx, docStr string, hasExtra bool, extraText string, skipRemovals bool) (completionPlan, []CompletionItem, bool) {
	s := cs.srv
	plan := completionPlan{
		params:       p,
		above:        above,
		current:      current,
		below:        below,
		funcCtx:      funcCtx,
		docStr:       docStr,
		hasExtra:     hasExtra,
		extraText:    extraText,
		skipRemovals: skipRemovals,
	}
	m := s.markerSet()
	plan.inlinePrompt = m.hasInlinePrompt(current)
	if !plan.inlinePrompt && !s.isTriggerEvent(p, current) {
		logging.Logf("lsp ", "%scompletion skip=no-trigger line=%d char=%d current=%q%s", logging.AnsiYellow, p.Position.Line, p.Position.Character, trimLen(current), logging.AnsiBase)
		return plan, []CompletionItem{}, true
	}
	if cs.shouldSuppressForChatTriggerEOL(current, p) {
		return plan, []CompletionItem{}, true
	}
	plan.inParams = inParamList(current, utf16OffsetToByteOffset(current, p.Position.Character))
	plan.manualInvoke = parseManualInvoke(p.Context)
	plan.cacheKey = s.completionCacheKey(p, above, current, below, funcCtx, plan.inParams, hasExtra, extraText)
	if plan.skipRemovals {
		// Pending items were built with prompt removals folded in.
		plan.cacheKey += "\x1fno-removals"
	}
	if pending := s.takePendingCompletion(plan.cacheKey); len(pending) > 0 {
		return plan, pending, true
	}
	if m.isBareDoubleOpen(current) || m.isBareDoubleOpen(below) {
		logging.Logf("lsp ", "%scompletion skip=empty-double-semicolon line=%d char=%d current=%q%s", logging.AnsiYellow, p.Position.Line, p.Position.Character, trimLen(current), logging.AnsiBase)
		return plan, []CompletionItem{}, true
	}
	if !plan.inParams && !cs.prefixHeuristicAllows(plan.inlinePrompt, current, p, plan.manualInvoke) {
		logging.Logf("lsp ", "%scompletion skip=short-prefix line=%d char=%d current=%q%s", logging.AnsiYellow, p.Position.Line, p.Position.Character, trimLen(current), logging.AnsiBase)
		return plan, []CompletionItem{}, true
	}
	return plan, nil, false
}

func (cs *completionService) runCompletionForSpec(ctx context.Context, plan completionPlan, spec requestSpec, client llm.Client) ([]CompletionItem, bool) {
	s := cs.srv
	sortPrefix := fmt.Sprintf("%04d", spec.index)
	targets := s.targetsFor(spec)
	for _, target := range targets {
		modelKey := target.Model
		if modelKey == "" {
			modelKey = target.Client.DefaultModel()
		}
		cacheKey := completionTargetCacheKey(plan.cacheKey, target.Name, modelKey)
		if cached, ok := s.completionCacheGet(cacheKey); ok && strings.TrimSpace(cached) != "" {
			logging.Logf("lsp ", "completion cache hit uri=%s line=%d char=%d preview=%s%s%s",
				plan.params.TextDocument.URI, plan.params.Position.Line, plan.params.Position.Character,
				logging.AnsiGreen, logging.PreviewForLog(cached), logging.AnsiBase)
			detail := fmt.Sprintf("Hexai %s:%s", target.Name, modelKey)
			items := s.makeCompletionItems(plan, cached, detail, sortPrefix)
			return items, true
		}
	}
	if items, ok := cs.tryProviderNativeCompletion(ctx, plan, spec, sortPrefix); ok {
		return items, true
	}
	if items, ok := cs.executeChatCompletion(ctx, plan, spec, sortPrefix); ok {
		return items, true
	}
	// If the primary route (native and generic) was unavailable, allow a
	// fallback with native support to produce the completion.
	if spec.fallbackProvider != "" {
		fallback := requestSpec{
			provider:      spec.fallbackProvider,
			entry:         appconfig.SurfaceConfig{Provider: spec.fallbackProvider, Model: spec.entry.FallbackModel},
			fallbackModel: spec.entry.FallbackModel,
			options:       spec.options,
			index:         spec.index,
		}
		if items, ok := cs.tryProviderNativeCompletion(ctx, plan, fallback, sortPrefix); ok {
			return items, true
		}
	}
	return nil, false
}

func (cs *completionService) executeChatCompletion(ctx context.Context, plan completionPlan, spec requestSpec, sortPrefix string) ([]CompletionItem, bool) {
	s := cs.srv
	messages := cs.buildCompletionMessages(plan.inlinePrompt, plan.hasExtra, plan.extraText, plan.inParams, plan.params, plan.above, plan.current, plan.below, plan.funcCtx)
	sentSize := chatrun.SentBytes(messages)
	s.incSentCounters(sentSize)
	// Completion never streams to a writer; Invoke collects the full text and
	// keeps this path aligned with chatWithStats and the other surfaces.
	result, err := llm.Chat(ctx, s.targetsFor(spec), messages, spec.options...)
	if err != nil {
		logging.Logf("lsp ", "llm completion error: %v", err)
		return nil, false
	}
	text := result.Text
	client := result.Target.Client
	logFallback(surfaceCompletion, spec, result.Target, "route-fallback")
	providerName := result.Target.Name
	if providerName == "" {
		providerName = client.Name()
	}
	s.incRecvCounters(len(text))
	modelUsed := result.Target.Model
	if modelUsed == "" {
		modelUsed = client.DefaultModel()
	}
	// Update global stats cache; log but don't fail on stats errors
	if err := stats.Update(ctx, providerName, modelUsed, sentSize, len(text)); err != nil {
		logging.Logf("lsp ", "stats update error: %v", err)
	}
	s.logLLMStatsFor(providerName, modelUsed)
	trimmed := strings.TrimSpace(text)
	cursorByte := utf16OffsetToByteOffset(plan.current, plan.params.Position.Character)
	cleaned := cs.postProcessCompletion(trimmed, plan.current[:cursorByte], plan.current)
	if cleaned == "" {
		return nil, false
	}
	detail := fmt.Sprintf("Hexai %s:%s", providerName, modelUsed)
	providerKey := providerName
	cacheKey := completionTargetCacheKey(plan.cacheKey, providerKey, modelUsed)
	s.completionCachePut(cacheKey, cleaned)
	items := s.makeCompletionItems(plan, cleaned, detail, sortPrefix)
	return items, true
}

// parseManualInvoke inspects the LSP completion context and reports whether the user manually invoked completion.
func parseManualInvoke(ctx any) bool {
	if ctx == nil {
		return false
	}
	var c struct {
		TriggerKind int `json:"triggerKind"`
	}
	if raw, ok := ctx.(json.RawMessage); ok {
		if err := json.Unmarshal(raw, &c); err != nil {
			logging.Logf("lsp ", "parseManualInvoke: unmarshal raw context: %v", err)
		}
	} else {
		b, err := json.Marshal(ctx)
		if err != nil {
			logging.Logf("lsp ", "parseManualInvoke: marshal context: %v", err)
		} else if err := json.Unmarshal(b, &c); err != nil {
			logging.Logf("lsp ", "parseManualInvoke: unmarshal context: %v", err)
		}
	}
	return c.TriggerKind == 1
}

// shouldSuppressForChatTriggerEOL returns true when a chat trigger like ">" follows ?, !, :, or ; at EOL.
func (cs *completionService) shouldSuppressForChatTriggerEOL(current string, p CompletionParams) bool {
	s := cs.srv
	t := strings.TrimRight(current, " \t")
	suffix, prefixes, _ := s.chatConfig()
	if suffix == "" {
		return false
	}
	if len(t) <= len(suffix) || !strings.HasSuffix(t, suffix) {
		return false
	}
	if hasTriggerPrefix(t[:len(t)-len(suffix)], prefixes) {
		logging.Logf("lsp ", "completion skip=chat-trigger-eol uri=%s line=%d", p.TextDocument.URI, p.Position.Line)
		return true
	}
	return false
}

// prefixHeuristicAllows applies minimal prefix rules unless inlinePrompt or structural triggers apply.
func (cs *completionService) prefixHeuristicAllows(inlinePrompt bool, current string, p CompletionParams, manualInvoke bool) bool {
	s := cs.srv
	// Convert UTF-16 offset to byte offset for correct multi-byte handling,
	// then clamp to the line length.
	idx := utf16OffsetToByteOffset(current, p.Position.Character)
	if idx > len(current) {
		idx = len(current)
	}
	allowNoPrefix := inlinePrompt
	if idx > 0 {
		ch := current[idx-1]
		if ch == '.' || ch == ':' || ch == '/' || ch == '_' || ch == ')' {
			allowNoPrefix = true
		}
	}
	if allowNoPrefix {
		return true
	}
	// Walk left over whitespace
	j := idx
	for j > 0 {
		c := current[j-1]
		if c == ' ' || c == '\t' {
			j--
			continue
		}
		break
	}
	start := computeWordStart(current, j)
	min := 1
	if manualInvoke {
		if v := s.manualInvokeMinPrefix(); v >= 0 {
			min = v
		}
	}
	return j-start >= min
}

func completionTargetCacheKey(planCacheKey, provider, model string) string {
	return planCacheKey + "|" + provider + ":" + model
}

// postProcessNativeCompletion strips duplicates and applies indentation to the raw suggestion.
// Returns the cleaned text, or an empty string when the suggestion should be discarded.
func (cs *completionService) postProcessNativeCompletion(raw, current string, charOffset int) string {
	s := cs.srv
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return ""
	}
	cByte := utf16OffsetToByteOffset(current, charOffset)
	leftOfCursor := current[:cByte]
	cleaned = stripDuplicateAssignmentPrefix(leftOfCursor, cleaned)
	if cleaned == "" {
		return ""
	}
	cleaned = stripDuplicateGeneralPrefix(leftOfCursor, cleaned)
	if cleaned == "" {
		return ""
	}
	if strings.TrimSpace(cleaned) != "" && s.markerSet().hasDoubleOpen(current) {
		if indent := leadingIndent(current); indent != "" {
			cleaned = applyIndent(indent, cleaned)
		}
	}
	// Guard against all-whitespace result without stripping intentional indentation.
	if strings.TrimSpace(cleaned) == "" {
		return ""
	}
	return cleaned
}

// tryProviderNativeCompletion attempts provider-native completion and returns items when successful.
func (cs *completionService) tryProviderNativeCompletion(ctx context.Context, plan completionPlan, spec requestSpec, sortPrefix string) ([]CompletionItem, bool) {
	s := cs.srv
	targets := s.targetsFor(spec)
	if len(targets) == 0 {
		return nil, false
	}
	// A primary without native support must use its generic chat route before
	// the fallback target is considered. This preserves one chain per entry.
	if _, ok := targets[0].Client.(llm.CodeCompleter); !ok {
		return nil, false
	}
	p := plan.params
	// Like the other context builders, respect max_context_tokens (about
	// four bytes per token) on each side of the cursor.
	before, after := s.docBeforeAfterLimited(p.TextDocument.URI, p.Position, s.maxContextTokens()*4)
	path := uriToPath(p.TextDocument.URI)
	if path == "" {
		path = p.TextDocument.URI
	}
	cfg := s.currentConfig()
	prompt := renderTemplate(cfg.PromptNativeCompletion, map[string]string{
		"path":   path,
		"before": before,
	})
	provider := targets[0].Name
	if provider == "" {
		provider = llmutils.CanonicalProvider(cfg.Provider)
	}
	logging.Logf("lsp ", "completion path=codex provider=%s uri=%s", provider, path)
	ctx2, cancel2 := context.WithTimeout(ctx, 15*time.Second)
	defer cancel2()
	suggestions, target, err := nativeCodeCompletion(ctx2, cfg, spec, targets, provider, prompt, after)
	if err != nil || len(suggestions) == 0 {
		if err != nil {
			logging.Logf("lsp ", "completion path=codex error=%v (falling back)", err)
		}
		return nil, false
	}
	logFallback(surfaceCompletion, spec, target, "native-fallback")
	return cs.finishNativeCompletion(ctx2, plan, target, len(prompt)+len(after), suggestions[0], sortPrefix)
}

// nativeCodeCompletion asks the primary target for a native completion and,
// on a failover-worthy error, the fallback target.
func nativeCodeCompletion(ctx context.Context, cfg appconfig.App, spec requestSpec, targets []llm.Target, provider, prompt, after string) ([]string, llm.Target, error) {
	modelUsed := targets[0].Model
	if modelUsed == "" {
		modelUsed = targets[0].Client.DefaultModel()
	}
	tempVal := 0.0
	if val, ok := chooseSurfaceTemperature(cfg, spec.entry, provider, modelUsed); ok {
		tempVal = val
	}
	suggestions, target, err := llm.CodeCompletion(ctx, targets[:1], prompt, after, 1, "", tempVal)
	if err != nil && llm.ShouldFailover(ctx, err) && len(targets) > 1 {
		fallback := targets[1]
		fallbackTemp := 0.0
		if value, ok := chooseSurfaceTemperature(cfg, appconfig.SurfaceConfig{Provider: fallback.Name, Model: fallback.Model}, fallback.Name, fallback.Model); ok {
			fallbackTemp = value
		}
		suggestions, target, err = llm.CodeCompletion(ctx, targets[1:], prompt, after, 1, "", fallbackTemp)
	}
	return suggestions, target, err
}

// finishNativeCompletion records stats for a native completion, caches the
// cleaned suggestion and builds the completion items.
func (cs *completionService) finishNativeCompletion(ctx context.Context, plan completionPlan, target llm.Target, sentBytes int, suggestion, sortPrefix string) ([]CompletionItem, bool) {
	s := cs.srv
	client := target.Client
	modelUsed := target.Model
	if modelUsed == "" {
		modelUsed = client.DefaultModel()
	}
	provider := target.Name
	if provider == "" {
		provider = client.Name()
	}
	s.incSentCounters(sentBytes)
	s.incRecvCounters(len(suggestion))
	// Update global stats cache; log but don't fail on stats errors
	if err := stats.Update(ctx, provider, modelUsed, sentBytes, len(suggestion)); err != nil {
		logging.Logf("lsp ", "stats update error: %v", err)
	}
	s.logLLMStatsFor(provider, modelUsed)
	cleaned := cs.postProcessNativeCompletion(suggestion, plan.current, plan.params.Position.Character)
	if cleaned == "" {
		return nil, false
	}
	detail := fmt.Sprintf("Hexai %s:%s", provider, modelUsed)
	cacheKey := completionTargetCacheKey(plan.cacheKey, provider, modelUsed)
	s.completionCachePut(cacheKey, cleaned)
	return s.makeCompletionItems(plan, cleaned, detail, sortPrefix), true
}

// waitForDebounce sleeps until there has been no input activity for at least
// completionDebounce. If debounce is zero or ctx is done, it returns promptly.
func (cs *completionService) waitForDebounce(ctx context.Context) {
	s := cs.srv
	d := s.completionDebounce()
	if d <= 0 {
		return
	}
	for {
		last := s.chatSvc().lastActivity()
		if last.IsZero() {
			return
		}
		since := time.Since(last)
		if since >= d {
			return
		}
		rem := d - since
		timer := time.NewTimer(rem)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			// loop and re-evaluate in case input occurred during sleep
		}
	}
}

// buildCompletionMessages constructs the LLM messages for completion.
func (cs *completionService) buildCompletionMessages(inlinePrompt, hasExtra bool, extraText string, inParams bool, p CompletionParams, above, current, below, funcCtx string) []llm.Message {
	s := cs.srv
	vars := map[string]string{
		"file":     p.TextDocument.URI,
		"function": funcCtx,
		"above":    above,
		"current":  current,
		"below":    below,
		"char":     fmt.Sprintf("%d", p.Position.Character),
	}
	cfg := s.currentConfig()
	sys := cfg.PromptCompletionSystemGeneral
	userTpl := cfg.PromptCompletionUserGeneral
	if inParams {
		sys = cfg.PromptCompletionSystemParams
		userTpl = cfg.PromptCompletionUserParams
	}
	if inlinePrompt && strings.TrimSpace(cfg.PromptCompletionSystemInline) != "" {
		sys = cfg.PromptCompletionSystemInline
	}
	user := renderTemplate(userTpl, vars)
	messages := []llm.Message{{Role: "system", Content: sys}, {Role: "user", Content: user}}
	if hasExtra && strings.TrimSpace(extraText) != "" {
		extra := renderTemplate(cfg.PromptCompletionExtraHeader, map[string]string{"context": extraText})
		if strings.TrimSpace(extra) == "" {
			extra = extraText
		}
		messages = append(messages, llm.Message{Role: "user", Content: extra})
	}
	return messages
}

// postProcessCompletion normalizes and deduplicates completion text and applies indentation rules.
func (cs *completionService) postProcessCompletion(text string, leftOfCursor string, currentLine string) string {
	s := cs.srv
	cleaned := stripCodeFences(text)
	if cleaned != "" && strings.ContainsRune(cleaned, '`') {
		if inline := stripInlineCodeSpan(cleaned); strings.TrimSpace(inline) != "" {
			cleaned = inline
		}
	}
	if cleaned != "" {
		cleaned = stripDuplicateAssignmentPrefix(leftOfCursor, cleaned)
	}
	if cleaned != "" {
		cleaned = stripDuplicateGeneralPrefix(leftOfCursor, cleaned)
	}
	if cleaned != "" && s.markerSet().hasDoubleOpen(currentLine) {
		if indent := leadingIndent(currentLine); indent != "" {
			cleaned = applyIndent(indent, cleaned)
		}
	}
	return cleaned
}
