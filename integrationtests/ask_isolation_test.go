//go:build integration

package integrationtests

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSuiteIsolation(t *testing.T) {
	dir := t.TempDir()
	rc := filepath.Join(dir, "taskrc")
	if err := os.WriteFile(rc, []byte("confirmation=off\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TASKRC", rc)
	t.Setenv("TASKDATA", filepath.Join(dir, "data"))
	cache := filepath.Join(dir, "cache")
	t.Setenv("XDG_CACHE_HOME", cache)

	const sentinel = "existing control task"
	if out, err := exec.CommandContext(t.Context(), "task", "add", "project:hexai", "+integrationtest", sentinel).CombinedOutput(); err != nil {
		t.Fatalf("seed control task: %v\n%s", err, out)
	}
	before, stderr, code := runTask(t.Context(), []string{"export"})
	if code != 0 {
		t.Fatal(stderr.String())
	}
	runChildTest(t, "TestHelp")
	if _, err := findTaskUUIDByDescription(t.Context(), sentinel); err != nil {
		t.Fatalf("TestHelp changed the outer task database: %v", err)
	}
	runChildTest(t, "TestAdd")
	after, stderr, code := runTask(t.Context(), []string{"export"})
	if code != 0 || !bytes.Equal(before.Bytes(), after.Bytes()) {
		t.Fatalf("outer database changed: before=%s after=%s stderr=%s", before.String(), after.String(), stderr.String())
	}
	if _, err := os.Stat(aliasCachePath(t, cache)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no alias cache in outer environment, got %v", err)
	}
}

func runChildTest(t *testing.T, name string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), exe, "-test.run=^"+name+"$").CombinedOutput(); err != nil {
		t.Fatalf("run %s: %v\n%s", name, err, out)
	}
}
