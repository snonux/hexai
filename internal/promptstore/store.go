// Package promptstore provides a prompt storage interface and JSONL-based implementation.
package promptstore

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"

	"git.buetow.org/hexai/internal/textutil"
)

// PromptStore defines the interface for prompt storage operations.
// Allows easy mocking in tests.
type PromptStore interface {
	// List returns prompts with pagination support.
	// cursor is the pagination token (empty for first page).
	// limit is the max prompts to return per page.
	List(cursor string, limit int) ([]Prompt, string, error)

	// Get retrieves a prompt by name.
	Get(name string) (*Prompt, error)

	// Create adds a new prompt.
	Create(prompt *Prompt) error

	// Update modifies an existing prompt.
	Update(prompt *Prompt) error

	// Delete removes a prompt by name.
	Delete(name string) error

	// SearchByTags finds prompts matching all given tags (AND logic).
	SearchByTags(tags []string) ([]Prompt, error)
}

// JSONLStore is a file-based prompt store using JSONL format.
// Built-in prompts are loaded from code, user prompts are stored in user.jsonl.
// Automatically creates backups before any write operation.
type JSONLStore struct {
	dataDir string
	mu      sync.RWMutex

	// File operation functions (can be mocked for testing)
	readFileFn  func(string) ([]byte, error)
	writeFileFn func(string, []byte, os.FileMode) error

	// Backup settings
	maxBackups int // Maximum number of backups to keep (0 = unlimited)

	// cache holds the parsed user.jsonl, invalidated by modtime/size changes
	// and by every write through the store.
	cache userPromptCache
}

// NewJSONLStore creates a new JSONL-based prompt store.
// dataDir should be an absolute path (e.g., ~/.local/share/hexai/prompts/).
func NewJSONLStore(dataDir string) (PromptStore, error) {
	// Ensure directory exists
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("cannot create prompts directory: %w", err)
	}

	// Create backups subdirectory
	backupDir := filepath.Join(dataDir, "backups")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return nil, fmt.Errorf("cannot create backups directory: %w", err)
	}

	store := &JSONLStore{
		dataDir:     dataDir,
		readFileFn:  os.ReadFile,
		writeFileFn: textutil.WriteFileAtomic,
		maxBackups:  10, // Keep last 10 backups
	}

	return store, nil
}

// List returns prompts with pagination.
// Returns both built-in prompts (from code) and user prompts (from user.jsonl).
func (s *JSONLStore) List(cursor string, limit int) ([]Prompt, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if limit <= 0 {
		limit = 100 // Default limit
	}

	// Load all prompts from both files
	allPrompts, err := s.loadAllPrompts()
	if err != nil {
		return nil, "", err
	}

	// Sort by name for consistent ordering
	sort.Slice(allPrompts, func(i, j int) bool {
		return allPrompts[i].Name < allPrompts[j].Name
	})

	// Handle pagination
	startIdx := 0
	if cursor != "" {
		// Simple cursor: index as string; a malformed cursor leaves startIdx at 0.
		_, _ = fmt.Sscanf(cursor, "%d", &startIdx)
	}

	if startIdx >= len(allPrompts) {
		return []Prompt{}, "", nil
	}

	endIdx := startIdx + limit
	if endIdx > len(allPrompts) {
		endIdx = len(allPrompts)
	}

	result := allPrompts[startIdx:endIdx]
	nextCursor := ""
	if endIdx < len(allPrompts) {
		nextCursor = fmt.Sprintf("%d", endIdx)
	}

	return result, nextCursor, nil
}

// Get retrieves a prompt by name.
func (s *JSONLStore) Get(name string) (*Prompt, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	allPrompts, err := s.loadAllPrompts()
	if err != nil {
		return nil, err
	}

	for _, p := range allPrompts {
		if p.Name == name {
			return &p, nil
		}
	}

	return nil, fmt.Errorf("prompt not found: %s", name)
}

// Create adds a new prompt to user.jsonl.
func (s *JSONLStore) Create(prompt *Prompt) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Check if prompt already exists in built-ins
	if s.isBuiltInPrompt(prompt.Name) {
		return fmt.Errorf("prompt already exists: %s (choose a different name)", prompt.Name)
	}

	// Check if prompt already exists in user prompts
	userPrompts, err := s.loadUserPrompts()
	if err != nil {
		return fmt.Errorf("load user prompts: %w", err)
	}
	for _, p := range userPrompts {
		if p.Name == prompt.Name {
			return fmt.Errorf("prompt already exists: %s", prompt.Name)
		}
	}

	// Rewrite atomically; back up only once the write is known to be valid.
	updated := append(append([]Prompt(nil), userPrompts...), *prompt)
	return s.backupAndWrite(updated)
}

// Update modifies an existing prompt in user.jsonl.
// Note: This rewrites the entire user.jsonl file.
// Cannot update built-in prompts (returns error).
func (s *JSONLStore) Update(prompt *Prompt) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Check if this is a built-in prompt (cannot be updated)
	if s.isBuiltInPrompt(prompt.Name) {
		return fmt.Errorf("cannot update built-in prompt: %s (create a new prompt with a different name instead)", prompt.Name)
	}

	// Load user prompts (copied: the cached slice must not be mutated)
	cached, err := s.loadUserPrompts()
	if err != nil {
		return err
	}
	userPrompts := append([]Prompt(nil), cached...)

	// Find and update prompt
	found := false
	for i, p := range userPrompts {
		if p.Name == prompt.Name {
			userPrompts[i] = *prompt
			found = true
			break
		}
	}

	if !found {
		return fmt.Errorf("prompt not found in user.jsonl: %s", prompt.Name)
	}

	return s.backupAndWrite(userPrompts)
}

// Delete removes a prompt from user.jsonl.
// Cannot delete built-in prompts (returns error).
func (s *JSONLStore) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Check if this is a built-in prompt (cannot be deleted)
	if s.isBuiltInPrompt(name) {
		return fmt.Errorf("cannot delete built-in prompt: %s", name)
	}

	// Load user prompts
	userPrompts, err := s.loadUserPrompts()
	if err != nil {
		return err
	}

	// Filter out deleted prompt
	var filtered []Prompt
	found := false
	for _, p := range userPrompts {
		if p.Name != name {
			filtered = append(filtered, p)
		} else {
			found = true
		}
	}

	if !found {
		return fmt.Errorf("prompt not found: %s", name)
	}

	return s.backupAndWrite(filtered)
}

// SearchByTags finds prompts matching all given tags.
func (s *JSONLStore) SearchByTags(tags []string) ([]Prompt, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	allPrompts, err := s.loadAllPrompts()
	if err != nil {
		return nil, err
	}

	if len(tags) == 0 {
		return allPrompts, nil
	}

	var results []Prompt
	for _, p := range allPrompts {
		if s.hasAllTags(p.Tags, tags) {
			results = append(results, p)
		}
	}

	return results, nil
}

// hasAllTags checks if promptTags contains all searchTags.
func (s *JSONLStore) hasAllTags(promptTags, searchTags []string) bool {
	tagSet := make(map[string]bool)
	for _, t := range promptTags {
		tagSet[t] = true
	}

	for _, t := range searchTags {
		if !tagSet[t] {
			return false
		}
	}
	return true
}

// loadAllPrompts loads prompts from both built-in code and user.jsonl.
// Built-in prompts (from code) take precedence in case of name conflicts.
// Logs a warning to stderr if a user prompt conflicts with a built-in.
func (s *JSONLStore) loadAllPrompts() ([]Prompt, error) {
	// Load built-in prompts directly from code (no file needed)
	builtInPrompts := DefaultPrompts()

	// Load user prompts from user.jsonl
	userPrompts, err := s.loadUserPrompts()
	if err != nil {
		return nil, err
	}

	// Create a map of built-in prompt names for conflict detection
	builtInNames := make(map[string]bool)
	for _, p := range builtInPrompts {
		builtInNames[p.Name] = true
	}

	// Combine prompts, skipping user prompts that conflict with built-ins
	allPrompts := make([]Prompt, 0, len(builtInPrompts)+len(userPrompts))
	allPrompts = append(allPrompts, builtInPrompts...)

	for _, p := range userPrompts {
		if builtInNames[p.Name] {
			fmt.Fprintf(os.Stderr, "warning: skipping user prompt '%s' - conflicts with built-in\n", p.Name)
			continue
		}
		// Callers can edit returned prompts without changing the cached slices.
		p.Tags = slices.Clone(p.Tags)
		p.Arguments = slices.Clone(p.Arguments)
		p.Messages = slices.Clone(p.Messages)
		allPrompts = append(allPrompts, p)
	}

	return allPrompts, nil
}

// isBuiltInPrompt checks if a prompt with the given name exists in the built-in prompts.
// Returns true if the prompt is a built-in (read-only) prompt.
func (s *JSONLStore) isBuiltInPrompt(name string) bool {
	for _, p := range DefaultPrompts() {
		if p.Name == name {
			return true
		}
	}
	return false
}

// loadPromptsFromFile reads prompts from a JSONL file.
func (s *JSONLStore) loadPromptsFromFile(filename string) ([]Prompt, error) {
	path := filepath.Join(s.dataDir, filename)
	data, err := s.readFileFn(path)
	if err != nil {
		return nil, err
	}

	var prompts []Prompt
	lines := textutil.SplitLinesBytes(data)
	for i, line := range lines {
		if len(line) == 0 {
			continue
		}

		var p Prompt
		if err := json.Unmarshal(line, &p); err != nil {
			// Log error but continue parsing
			fmt.Fprintf(os.Stderr, "warning: cannot parse prompt at %s:%d: %v\n", filename, i+1, err)
			continue
		}
		prompts = append(prompts, p)
	}

	return prompts, nil
}

// writePromptsToFile writes prompts to a JSONL file.
func (s *JSONLStore) writePromptsToFile(filename string, prompts []Prompt) error {
	path := filepath.Join(s.dataDir, filename)

	var lines []byte
	for _, p := range prompts {
		data, err := json.Marshal(p)
		if err != nil {
			return fmt.Errorf("marshal prompt: %w", err)
		}
		lines = append(lines, data...)
		lines = append(lines, '\n')
	}

	s.cache.invalidate()
	if err := s.writeFileFn(path, lines, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", filename, err)
	}

	return nil
}
