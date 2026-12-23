package askcli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestEncodeTaskAliasID(t *testing.T) {
	t.Parallel()

	// Aliases are stored in reversed form so that the first character varies
	// quickly across consecutive IDs, improving shell tab-completion.
	tests := []struct {
		id   uint64
		want string
	}{
		{id: 0, want: "0"},
		{id: 9, want: "9"},
		{id: 10, want: "a"},
		{id: 35, want: "z"},
		{id: 36, want: "00"},
		{id: 37, want: "10"},
		{id: 71, want: "z0"},
		{id: 72, want: "01"},
		{id: 1331, want: "zz"},
		{id: 1332, want: "000"},
		{id: 1333, want: "100"},
	}

	for _, tc := range tests {
		if got := encodeTaskAliasID(tc.id); got != tc.want {
			t.Fatalf("encodeTaskAliasID(%d) = %q, want %q", tc.id, got, tc.want)
		}
	}
}

func TestDecodeTaskAliasID(t *testing.T) {
	t.Parallel()

	// Aliases are in reversed form (matching encodeTaskAliasID output), so
	// decodeTaskAliasID must reverse them back before decoding.
	tests := []struct {
		alias string
		want  uint64
		ok    bool
	}{
		{alias: "0", want: 0, ok: true},
		{alias: "z", want: 35, ok: true},
		{alias: "00", want: 36, ok: true},
		{alias: "10", want: 37, ok: true},
		{alias: "zz", want: 1331, ok: true},
		{alias: "000", want: 1332, ok: true},
		{alias: "", ok: false},
		{alias: "A", ok: false},
		{alias: "-", ok: false},
	}

	for _, tc := range tests {
		got, ok := decodeTaskAliasID(tc.alias)
		if ok != tc.ok {
			t.Fatalf("decodeTaskAliasID(%q) ok = %v, want %v", tc.alias, ok, tc.ok)
		}
		if ok && got != tc.want {
			t.Fatalf("decodeTaskAliasID(%q) = %d, want %d", tc.alias, got, tc.want)
		}
	}
}

func TestEnsureTaskAliases_PersistsAliasesAndTracksAccess(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)

	now := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &now)

	tasks := []TaskExport{{UUID: "uuid-1"}, {UUID: "uuid-2"}}
	aliases, err := deps.ensureTaskAliases(tasks)
	if err != nil {
		t.Fatalf("ensureTaskAliases returned error: %v", err)
	}
	if aliases["uuid-1"] != "0" || aliases["uuid-2"] != "1" {
		t.Fatalf("aliases = %#v, want sequential aliases", aliases)
	}

	path, err := deps.taskAliasCachePath()
	if err != nil {
		t.Fatalf("taskAliasCachePath: %v", err)
	}
	cache := readTaskAliasCacheForTest(t, path)
	if cache.NextID != 2 {
		t.Fatalf("NextID = %d, want 2", cache.NextID)
	}
	if len(cache.Entries) != 2 {
		t.Fatalf("len(Entries) = %d, want 2", len(cache.Entries))
	}

	now = time.Date(2026, 3, 27, 12, 0, 0, 0, time.UTC)
	aliases, err = deps.ensureTaskAliases([]TaskExport{{UUID: "uuid-2"}, {UUID: "uuid-3"}})
	if err != nil {
		t.Fatalf("ensureTaskAliases second call returned error: %v", err)
	}
	if aliases["uuid-2"] != "1" || aliases["uuid-3"] != "2" {
		t.Fatalf("second aliases = %#v, want existing+new aliases", aliases)
	}

	cache = readTaskAliasCacheForTest(t, path)
	if cache.NextID != 3 {
		t.Fatalf("NextID after second call = %d, want 3", cache.NextID)
	}
	entry := findTaskAliasEntry(t, cache, "uuid-2")
	if got := entry.LastAccessedAt; !got.Equal(now) {
		t.Fatalf("LastAccessedAt = %s, want %s", got, now)
	}
}

func TestEnsureTaskAliases_PrunesExpiredEntriesWithoutReusingIDs(t *testing.T) {
	dir := t.TempDir()

	now := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &now)

	path, err := deps.taskAliasCachePath()
	if err != nil {
		t.Fatalf("taskAliasCachePath: %v", err)
	}

	cache := taskAliasCache{
		NextID: 37,
		Entries: []taskAliasCacheEntry{
			{
				UUID:           "expired",
				Alias:          "z",
				CreatedAt:      time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
				LastAccessedAt: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
			},
			{
				UUID:           "fresh",
				Alias:          "00",
				CreatedAt:      time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
				LastAccessedAt: time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC),
			},
		},
	}
	if err := cache.save(path); err != nil {
		t.Fatalf("save seed cache: %v", err)
	}

	aliases, err := deps.ensureTaskAliases([]TaskExport{{UUID: "fresh"}, {UUID: "new-task"}})
	if err != nil {
		t.Fatalf("ensureTaskAliases returned error: %v", err)
	}
	if aliases["fresh"] != "00" {
		t.Fatalf("fresh alias = %q, want 00", aliases["fresh"])
	}
	if aliases["new-task"] != "10" {
		t.Fatalf("new-task alias = %q, want 10", aliases["new-task"])
	}

	cache = readTaskAliasCacheForTest(t, path)
	if cache.NextID != 38 {
		t.Fatalf("NextID = %d, want 38", cache.NextID)
	}
	if len(cache.Entries) != 2 {
		t.Fatalf("len(Entries) = %d, want 2 after prune", len(cache.Entries))
	}
	if hasTaskAliasEntry(cache, "expired") {
		t.Fatalf("expired entry should have been pruned")
	}
}

func TestEnsureTaskAliases_DoesNotPruneEntriesAt120DayBoundary(t *testing.T) {
	dir := t.TempDir()

	now := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &now)

	path, err := deps.taskAliasCachePath()
	if err != nil {
		t.Fatalf("taskAliasCachePath: %v", err)
	}

	boundary := now.Add(-taskAliasCacheTTL)
	cache := taskAliasCache{
		NextID: 37,
		Entries: []taskAliasCacheEntry{
			{
				UUID:           "boundary",
				Alias:          "z",
				CreatedAt:      boundary,
				LastAccessedAt: boundary,
			},
		},
	}
	if err := cache.save(path); err != nil {
		t.Fatalf("save seed cache: %v", err)
	}

	aliases, err := deps.ensureTaskAliases([]TaskExport{{UUID: "boundary"}})
	if err != nil {
		t.Fatalf("ensureTaskAliases returned error: %v", err)
	}
	if aliases["boundary"] != "z" {
		t.Fatalf("boundary alias = %q, want z", aliases["boundary"])
	}

	cache = readTaskAliasCacheForTest(t, path)
	if !hasTaskAliasEntry(cache, "boundary") {
		t.Fatal("boundary entry should not have been pruned")
	}
}

func TestEnsureTaskAliases_CorruptedCacheIsResetGracefully(t *testing.T) {
	dir := t.TempDir()
	deps := testTaskAliasCacheDeps(dir, nil)

	path, err := deps.taskAliasCachePath()
	if err != nil {
		t.Fatalf("taskAliasCachePath: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	// Write a corrupted cache (e.g. two JSON objects concatenated due to a
	// concurrent write race). The function must recover gracefully by resetting
	// the cache instead of returning an error.
	if err := os.WriteFile(path, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	aliases, err := deps.ensureTaskAliases([]TaskExport{{UUID: "uuid-1"}})
	if err != nil {
		t.Fatalf("expected graceful recovery from corrupted cache, got error: %v", err)
	}
	// A fresh alias should have been assigned after the corrupt file was discarded.
	if aliases["uuid-1"] == "" {
		t.Fatal("expected alias to be assigned after cache reset")
	}
	// The corrupt file should have been removed and replaced with a valid one.
	if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
		t.Fatal("expected a new cache file to be written after reset")
	}
}

func TestEnsureTaskAliases_RepairsStaleNextIDWithoutReusingAlias(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &now)

	path, err := deps.taskAliasCachePath()
	if err != nil {
		t.Fatalf("taskAliasCachePath: %v", err)
	}

	// NextID is stale (36) while an entry already claims alias "00" (id 36).
	// Before the fix validate() hard-failed here and bricked every ask
	// subcommand until the cache file was manually deleted. Now sanitize()
	// repairs NextID to maxID+1 so the new task gets a fresh alias (id 37 ->
	// "10") instead of reusing "00".
	cache := taskAliasCache{
		NextID: 36,
		Entries: []taskAliasCacheEntry{
			{UUID: "uuid-1", Alias: "00", CreatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)},
		},
	}
	if err := cache.save(path); err != nil {
		t.Fatalf("save seed cache: %v", err)
	}

	aliases, err := deps.ensureTaskAliases([]TaskExport{{UUID: "uuid-1"}, {UUID: "uuid-2"}})
	if err != nil {
		t.Fatalf("expected graceful repair of stale NextID, got error: %v", err)
	}
	if aliases["uuid-1"] != "00" {
		t.Fatalf("uuid-1 alias = %q, want existing 00", aliases["uuid-1"])
	}
	if aliases["uuid-2"] != "10" {
		t.Fatalf("uuid-2 alias = %q, want fresh 10 (no reuse of 00)", aliases["uuid-2"])
	}

	cache = readTaskAliasCacheForTest(t, path)
	if cache.NextID != 38 {
		t.Fatalf("NextID = %d, want 38 after repairing and adding one alias", cache.NextID)
	}
}

// TestEnsureTaskAliases_SanitizesDuplicateUUID is a regression test for the
// hard-brick bug: a cache with a duplicated UUID (e.g. from a past bug or a
// manual edit) used to make every ask subcommand fail. Now sanitize() drops the
// duplicate entry and the CLI keeps working, preserving the valid aliases.
func TestEnsureTaskAliases_SanitizesDuplicateUUID(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &now)

	path, err := deps.taskAliasCachePath()
	if err != nil {
		t.Fatalf("taskAliasCachePath: %v", err)
	}

	seed := taskAliasCache{
		NextID: 39,
		Entries: []taskAliasCacheEntry{
			{UUID: "dup", Alias: "00", CreatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)},
			{UUID: "dup", Alias: "10", CreatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)},
			{UUID: "uniq", Alias: "20", CreatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)},
		},
	}
	if err := seed.save(path); err != nil {
		t.Fatalf("save seed cache: %v", err)
	}

	aliases, err := deps.ensureTaskAliases([]TaskExport{{UUID: "dup"}, {UUID: "uniq"}})
	if err != nil {
		t.Fatalf("expected graceful recovery from duplicate UUID, got error: %v", err)
	}
	if aliases["dup"] != "00" {
		t.Fatalf("dup alias = %q, want first occurrence 00", aliases["dup"])
	}
	if aliases["uniq"] != "20" {
		t.Fatalf("uniq alias = %q, want 20", aliases["uniq"])
	}

	cache := readTaskAliasCacheForTest(t, path)
	if len(cache.Entries) != 2 {
		t.Fatalf("len(Entries) = %d, want 2 after dropping duplicate UUID", len(cache.Entries))
	}
	seen := map[string]int{}
	for _, e := range cache.Entries {
		seen[e.UUID]++
	}
	if seen["dup"] != 1 || seen["uniq"] != 1 {
		t.Fatalf("duplicate UUID not removed: %+v", seen)
	}
}

// TestEnsureTaskAliases_SanitizesDuplicateAlias ensures a duplicated alias
// string (independent of UUID) is also quarantined rather than bricking the
// CLI.
func TestEnsureTaskAliases_SanitizesDuplicateAlias(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &now)

	path, err := deps.taskAliasCachePath()
	if err != nil {
		t.Fatalf("taskAliasCachePath: %v", err)
	}

	seed := taskAliasCache{
		NextID: 38,
		Entries: []taskAliasCacheEntry{
			{UUID: "uuid-a", Alias: "00", CreatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)},
			{UUID: "uuid-b", Alias: "00", CreatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)},
		},
	}
	if err := seed.save(path); err != nil {
		t.Fatalf("save seed cache: %v", err)
	}

	aliases, err := deps.ensureTaskAliases([]TaskExport{{UUID: "uuid-a"}, {UUID: "uuid-b"}})
	if err != nil {
		t.Fatalf("expected graceful recovery from duplicate alias, got error: %v", err)
	}
	if aliases["uuid-a"] != "00" {
		t.Fatalf("uuid-a alias = %q, want first occurrence 00", aliases["uuid-a"])
	}
	// uuid-b lost its duplicate alias and must have been reassigned a fresh one.
	if aliases["uuid-b"] == "" || aliases["uuid-b"] == "00" {
		t.Fatalf("uuid-b alias = %q, want a fresh non-duplicate alias", aliases["uuid-b"])
	}

	cache := readTaskAliasCacheForTest(t, path)
	seen := map[string]int{}
	for _, e := range cache.Entries {
		seen[e.Alias]++
	}
	for alias, n := range seen {
		if n != 1 {
			t.Fatalf("alias %q appears %d times after sanitize", alias, n)
		}
	}
}

// TestEnsureTaskAliases_PersistsSanitizedStateWithNoOtherChange isolates the
// `changed := cache.prune(now) || cache.repaired` wiring. It seeds a cache whose
// only good entry already has LastAccessedAt == now (so ensureAliases reports no
// update) and whose prune changes nothing, leaving cache.repaired as the SOLE
// reason a save happens. If the `|| cache.repaired` term were removed, no save
// would run and the bad entry would remain on disk — this test catches that.
func TestEnsureTaskAliases_PersistsSanitizedStateWithNoOtherChange(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &now)

	path, err := deps.taskAliasCachePath()
	if err != nil {
		t.Fatalf("taskAliasCachePath: %v", err)
	}

	// NextID=37 is valid (good alias "00" decodes to id 36), so sanitize must NOT
	// repair NextID here; the only repair is dropping the invalid-alias entry,
	// which sets repaired=true. good.LastAccessedAt == now so ensureAliases reports
	// no access update, and prune keeps the fresh entry — no other change.
	seed := taskAliasCache{
		NextID: 37,
		Entries: []taskAliasCacheEntry{
			{UUID: "bad", Alias: "A", CreatedAt: now, LastAccessedAt: now},
			{UUID: "good", Alias: "00", CreatedAt: now, LastAccessedAt: now},
		},
	}
	if err := seed.save(path); err != nil {
		t.Fatalf("save seed cache: %v", err)
	}

	aliases, err := deps.ensureTaskAliases([]TaskExport{{UUID: "good"}})
	if err != nil {
		t.Fatalf("expected graceful recovery, got error: %v", err)
	}
	if aliases["good"] != "00" {
		t.Fatalf("good alias = %q, want 00", aliases["good"])
	}

	// The sanitized state must have been persisted even though no access update
	// or prune changed anything — i.e. solely because cache.repaired was set.
	cache := readTaskAliasCacheForTest(t, path)
	if hasTaskAliasEntry(cache, "bad") {
		t.Fatal("invalid-alias entry should have been dropped on disk (save driven only by repaired flag)")
	}
	if !hasTaskAliasEntry(cache, "good") {
		t.Fatal("valid entry should have been preserved on disk")
	}
	if cache.NextID != 37 {
		t.Fatalf("NextID = %d, want 37 (no NextID repair expected here)", cache.NextID)
	}
}

// TestEnsureTaskAliases_SanitizesInvalidAlias ensures an entry with an alias
// that does not decode (e.g. a manual edit typo) is dropped rather than
// bricking the CLI.
func TestEnsureTaskAliases_SanitizesInvalidAlias(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &now)

	path, err := deps.taskAliasCachePath()
	if err != nil {
		t.Fatalf("taskAliasCachePath: %v", err)
	}

	seed := taskAliasCache{
		NextID: 37,
		Entries: []taskAliasCacheEntry{
			{UUID: "bad", Alias: "A", CreatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)},
			{UUID: "good", Alias: "00", CreatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)},
		},
	}
	if err := seed.save(path); err != nil {
		t.Fatalf("save seed cache: %v", err)
	}

	aliases, err := deps.ensureTaskAliases([]TaskExport{{UUID: "good"}, {UUID: "new"}})
	if err != nil {
		t.Fatalf("expected graceful recovery from invalid alias, got error: %v", err)
	}
	if aliases["good"] != "00" {
		t.Fatalf("good alias = %q, want 00", aliases["good"])
	}
	if aliases["new"] == "" {
		t.Fatal("expected a fresh alias for the new task")
	}

	cache := readTaskAliasCacheForTest(t, path)
	if hasTaskAliasEntry(cache, "bad") {
		t.Fatal("invalid-alias entry should have been dropped")
	}
	if !hasTaskAliasEntry(cache, "good") {
		t.Fatal("valid entry should have been preserved")
	}
}

func TestEnsureTaskAliases_ConcurrentCallsDoNotRaceOnTempFile(t *testing.T) {
	dir := t.TempDir()

	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &now)

	const goroutines = 16
	uuids := make([]string, goroutines)
	for i := range uuids {
		uuids[i] = fmt.Sprintf("uuid-%02d", i)
	}

	// Release all goroutines simultaneously to maximise the chance of a race
	// before the fix (shared .tmp filename + concurrent rename) and to prove
	// the fix's locking serialises load/modify/save correctly.
	var start sync.WaitGroup
	start.Add(1)
	var done sync.WaitGroup
	errs := make([]error, goroutines)
	for i := 0; i < goroutines; i++ {
		done.Add(1)
		go func(idx int) {
			defer done.Done()
			start.Wait()
			_, err := deps.ensureTaskAliases([]TaskExport{{UUID: uuids[idx]}})
			errs[idx] = err
		}(i)
	}
	start.Done()
	done.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d: ensureTaskAliases returned error: %v", i, err)
		}
	}

	path, err := deps.taskAliasCachePath()
	if err != nil {
		t.Fatalf("taskAliasCachePath: %v", err)
	}
	cache := readTaskAliasCacheForTest(t, path)
	if got, want := len(cache.Entries), goroutines; got != want {
		t.Fatalf("len(Entries) = %d, want %d (cache lost updates under concurrency)", got, want)
	}
	if got, want := cache.NextID, uint64(goroutines); got != want {
		t.Fatalf("NextID = %d, want %d", got, want)
	}
	for _, uuid := range uuids {
		if !hasTaskAliasEntry(cache, uuid) {
			t.Fatalf("expected entry for %s after concurrent writes", uuid)
		}
	}
	// Aliases must be unique — if save() is racy, two UUIDs could share an
	// alias because both processes saw the same NextID.
	seen := make(map[string]string, len(cache.Entries))
	for _, entry := range cache.Entries {
		if existing, ok := seen[entry.Alias]; ok {
			t.Fatalf("alias %q assigned to both %s and %s", entry.Alias, existing, entry.UUID)
		}
		seen[entry.Alias] = entry.UUID
	}

	// No leftover .tmp files should remain in the cache directory.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

func readTaskAliasCacheForTest(t *testing.T, path string) taskAliasCache {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	var cache taskAliasCache
	if err := json.Unmarshal(data, &cache); err != nil {
		t.Fatalf("Unmarshal(%s): %v", path, err)
	}
	return cache
}

func findTaskAliasEntry(t *testing.T, cache taskAliasCache, uuid string) taskAliasCacheEntry {
	t.Helper()

	for _, entry := range cache.Entries {
		if entry.UUID == uuid {
			return entry
		}
	}
	t.Fatalf("missing alias entry for %q", uuid)
	return taskAliasCacheEntry{}
}

func hasTaskAliasEntry(cache taskAliasCache, uuid string) bool {
	for _, entry := range cache.Entries {
		if entry.UUID == uuid {
			return true
		}
	}
	return false
}
