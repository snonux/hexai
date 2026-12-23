package promptstore

import (
	"os"
	"path/filepath"
	"sync"
)

// userFile is the JSONL file holding user-defined prompts.
const userFile = "user.jsonl"

// userPromptCache memoises the parsed user.jsonl so List/Get/SearchByTags do
// not re-read and re-parse the file on every call. An entry is valid while the
// file's identity, size and modification time are unchanged; writes through
// the store invalidate it explicitly.
type userPromptCache struct {
	mu      sync.Mutex
	info    os.FileInfo
	prompts []Prompt
}

func (c *userPromptCache) get(info os.FileInfo) ([]Prompt, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.info == nil || !os.SameFile(c.info, info) || c.info.Size() != info.Size() || !c.info.ModTime().Equal(info.ModTime()) {
		return nil, false
	}
	return c.prompts, true
}

func (c *userPromptCache) put(info os.FileInfo, prompts []Prompt) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.info, c.prompts = info, prompts
}

func (c *userPromptCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.info, c.prompts = nil, nil
}

// loadUserPrompts returns the parsed user prompts, or nil when user.jsonl
// does not exist. The returned slice is shared with the cache: callers must
// copy it before modifying.
func (s *JSONLStore) loadUserPrompts() ([]Prompt, error) {
	info, err := os.Stat(filepath.Join(s.dataDir, userFile))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if prompts, ok := s.cache.get(info); ok {
		return prompts, nil
	}
	prompts, err := s.loadPromptsFromFile(userFile)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.cache.put(info, prompts)
	return prompts, nil
}
