package promptstore

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func newTestPrompt(name string) *Prompt {
	return &Prompt{Name: name, Title: name, Messages: []PromptMessage{{Role: "user", Content: MessageContent{Type: "text", Text: "x"}}}, Created: time.Now(), Updated: time.Now()}
}

func TestReturnedPromptEditsRequireUpdate(t *testing.T) {
	for _, method := range []string{"Get", "List", "SearchByTags", "SearchByTagsEmpty"} {
		t.Run(method, func(t *testing.T) {
			dir := t.TempDir()
			open := func() PromptStore {
				store, err := NewJSONLStore(dir)
				if err != nil {
					t.Fatal(err)
				}
				return store
			}
			store := open()
			original := newTestPrompt("editable")
			original.Tags = []string{"original"}
			original.Arguments = []PromptArgument{{Name: "input"}}
			if err := store.Create(original); err != nil {
				t.Fatal(err)
			}

			edited := readEditablePrompt(t, store, method)
			edited.Tags[0] = "changed"
			edited.Arguments[0].Name = "changed"
			edited.Messages[0].Content.Text = "changed"

			check := func(stage string, s PromptStore, want *Prompt) {
				t.Helper()
				got := readEditablePrompt(t, s, "Get")
				if !slices.Equal(got.Tags, want.Tags) || !slices.Equal(got.Arguments, want.Arguments) ||
					!slices.Equal(got.Messages, want.Messages) {
					t.Errorf("%s: got tags %v, arguments %v, messages %v, want %v, %v, %v",
						stage, got.Tags, got.Arguments, got.Messages, want.Tags, want.Arguments, want.Messages)
				}
			}
			check("cached read", store, original)
			if err := store.Create(newTestPrompt("unrelated")); err != nil {
				t.Fatal(err)
			}
			check("reopened after Create", open(), original)
			if err := store.Update(edited); err != nil {
				t.Fatal(err)
			}
			check("reopened after Update", open(), edited)
		})
	}
}

func readEditablePrompt(t *testing.T, store PromptStore, method string) *Prompt {
	t.Helper()
	var prompts []Prompt
	var err error
	switch method {
	case "Get":
		p, err := store.Get("editable")
		if err != nil {
			t.Fatal(err)
		}
		return p
	case "List":
		prompts, _, err = store.List("", 0)
	case "SearchByTags":
		prompts, err = store.SearchByTags([]string{"original"})
	case "SearchByTagsEmpty":
		prompts, err = store.SearchByTags(nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	for i := range prompts {
		if prompts[i].Name == "editable" {
			return &prompts[i]
		}
	}
	t.Fatal("editable prompt missing")
	return nil
}

func TestUserPromptsCachedUntilFileChanges(t *testing.T) {
	dir := t.TempDir()
	ps, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := ps.(*JSONLStore)
	if err := store.Create(newTestPrompt("cached")); err != nil {
		t.Fatal(err)
	}
	reads := 0
	store.readFileFn = func(p string) ([]byte, error) { reads++; return os.ReadFile(p) }
	for i := 0; i < 3; i++ {
		if _, err := store.Get("cached"); err != nil {
			t.Fatal(err)
		}
	}
	if reads != 1 {
		t.Fatalf("reads = %d, want 1", reads)
	}
	// An external rewrite must be picked up.
	data, _ := os.ReadFile(filepath.Join(dir, userFile))
	ext := strings.Replace(string(data), `"name":"cached"`, `"name":"external"`, 1)
	if err := os.WriteFile(filepath.Join(dir, userFile), []byte(ext+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get("external"); err != nil {
		t.Fatalf("external change not observed: %v", err)
	}
	// Writes through the store invalidate the cache.
	if err := store.Create(newTestPrompt("second")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get("second"); err != nil {
		t.Fatal(err)
	}
}

func TestBackupsUniqueAndOnlyAfterValidation(t *testing.T) {
	dir := t.TempDir()
	ps, _ := NewJSONLStore(dir)
	store := ps.(*JSONLStore)
	store.maxBackups = 0
	for _, name := range []string{"a", "b", "c"} {
		if err := store.Create(newTestPrompt(name)); err != nil {
			t.Fatal(err)
		}
	}
	backups, _ := store.ListBackups()
	if len(backups) != 2 {
		t.Fatalf("backups = %v, want 2 distinct backups", backups)
	}
	if err := store.Update(newTestPrompt("missing")); err == nil {
		t.Fatal("expected update error")
	}
	if err := store.Delete("missing"); err == nil {
		t.Fatal("expected delete error")
	}
	if err := store.Create(newTestPrompt("a")); err == nil {
		t.Fatal("expected duplicate error")
	}
	if after, _ := store.ListBackups(); len(after) != len(backups) {
		t.Fatalf("failed operations created backups: %v", after)
	}
}

func TestRestoreBackupRejectsTraversal(t *testing.T) {
	ps, _ := NewJSONLStore(t.TempDir())
	store := ps.(*JSONLStore)
	for _, name := range []string{"../user.jsonl", "user.jsonl.x/../../etc", "", "other.txt", `user.jsonl.a\b`} {
		if err := store.RestoreBackup(name); err == nil || !strings.Contains(err.Error(), "invalid backup name") {
			t.Fatalf("RestoreBackup(%q) err = %v", name, err)
		}
	}
}
