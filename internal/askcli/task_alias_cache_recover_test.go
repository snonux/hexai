package askcli

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEnsureTaskAliases_CorruptCacheKeptAndNumberingContinues(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &now)
	path, err := deps.taskAliasCachePath()
	if err != nil {
		t.Fatalf("taskAliasCachePath: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	corrupt := []byte(`{"next_id": 5, "entries": [{"uuid": "a", "alias": "00"}` + "\x00garbage")
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	aliases, err := deps.ensureTaskAliases([]TaskExport{{UUID: "fresh"}})
	if err != nil {
		t.Fatalf("ensureTaskAliases: %v", err)
	}
	// "00" decodes to 36, so numbering must resume at 37 ("10").
	if got := aliases["fresh"]; got != encodeTaskAliasID(37) {
		t.Fatalf("alias = %q, want %q", got, encodeTaskAliasID(37))
	}
	kept, err := os.ReadFile(path + corruptTaskAliasCacheSuffix)
	if err != nil || string(kept) != string(corrupt) {
		t.Fatalf("corrupt file not kept aside: %v", err)
	}
	if cache := readTaskAliasCacheForTest(t, path); cache.NextID != 38 {
		t.Fatalf("NextID = %d, want 38", cache.NextID)
	}
}

func TestResolveTaskSelectorFromCache_PersistsCorruptRecovery(t *testing.T) {
	dir := t.TempDir()
	deps := testTaskAliasCacheDeps(dir, nil)
	path, err := deps.taskAliasCachePath()
	if err != nil {
		t.Fatalf("taskAliasCachePath: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"next_id": 9,`), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	_, _ = deps.resolveTaskSelectorFromCache("1", true)
	if cache := readTaskAliasCacheForTest(t, path); cache.NextID != 9 {
		t.Fatalf("NextID = %d, want 9 persisted after recovery", cache.NextID)
	}
}

func TestRecoverTaskAliasNextID(t *testing.T) {
	if got := recoverTaskAliasNextID([]byte("nothing useful")); got != 0 {
		t.Fatalf("recoverTaskAliasNextID(garbage) = %d, want 0", got)
	}
	if got := recoverTaskAliasNextID([]byte(`"next_id":3 "alias":"z"`)); got != 36 {
		t.Fatalf("recoverTaskAliasNextID = %d, want 36", got)
	}
}

func TestEnsureTaskAliases_SkipsRewriteForRecentAccess(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &now)
	path, err := deps.taskAliasCachePath()
	if err != nil {
		t.Fatalf("taskAliasCachePath: %v", err)
	}
	if _, err := deps.ensureTaskAliases([]TaskExport{{UUID: "u1"}}); err != nil {
		t.Fatalf("ensureTaskAliases: %v", err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if err := os.Chtimes(path, before.ModTime().Add(-time.Hour), before.ModTime().Add(-time.Hour)); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	marked, _ := os.Stat(path)
	now = now.Add(time.Hour)
	if _, err := deps.ensureTaskAliases([]TaskExport{{UUID: "u1"}}); err != nil {
		t.Fatalf("ensureTaskAliases: %v", err)
	}
	if _, err := deps.resolveTaskSelectorFromCache("0", true); err != nil {
		t.Fatalf("resolveTaskSelectorFromCache: %v", err)
	}
	after, _ := os.Stat(path)
	if !after.ModTime().Equal(marked.ModTime()) {
		t.Fatalf("cache rewritten for an access within %s", taskAliasAccessRefresh)
	}
	now = now.Add(taskAliasAccessRefresh)
	if _, err := deps.ensureTaskAliases([]TaskExport{{UUID: "u1"}}); err != nil {
		t.Fatalf("ensureTaskAliases: %v", err)
	}
	if e := findTaskAliasEntry(t, readTaskAliasCacheForTest(t, path), "u1"); !e.LastAccessedAt.Equal(now) {
		t.Fatalf("LastAccessedAt = %s, want refreshed to %s", e.LastAccessedAt, now)
	}
}

func TestEnsureAliases_BatchAssignsInOrderAndDedupes(t *testing.T) {
	now := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	cache := taskAliasCache{}
	cache.rebuildMaps()
	aliases, changed := cache.ensureAliases([]string{"c", "a", "", "c", "b"}, now)
	if !changed {
		t.Fatal("expected changed")
	}
	want := map[string]string{"c": "0", "a": "1", "b": "2"}
	for uuid, alias := range want {
		if aliases[uuid] != alias {
			t.Fatalf("aliases = %v, want %v", aliases, want)
		}
	}
	if cache.NextID != 3 || len(cache.Entries) != 3 || cache.Entries[0].UUID != "a" {
		t.Fatalf("unexpected cache state: %+v", cache)
	}
	if cache.byAlias["2"].UUID != "b" {
		t.Fatalf("maps not rebuilt: %+v", cache.byAlias)
	}
}
