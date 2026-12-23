package askcli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestHandleStart_BlockedWhenDependencyNotCompleted(t *testing.T) {
	dir := t.TempDir()
	fixedNow := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &fixedNow)

	writeTaskAliasCacheForTest(t, taskAliasCache{
		NextID: 2,
		Entries: []taskAliasCacheEntry{
			{UUID: "main-uuid", Alias: "0", CreatedAt: fixedNow},
			{UUID: "dep-uuid", Alias: "1", CreatedAt: fixedNow},
		},
	}, deps)

	var startCalls int
	d := NewDispatcher(&spyRunner{runFn: func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
		switch {
		case len(args) == 2 && args[0] == "uuid:main-uuid" && args[1] == "export":
			_, _ = io.WriteString(stdout, `[{"uuid":"main-uuid","description":"Main","status":"pending","priority":"M","tags":[],"urgency":0,"depends":["dep-uuid"]}]`)
			return 0, nil
		case len(args) == 2 && args[0] == "uuid:main-uuid" && args[1] == "start":
			startCalls++
			return 0, nil
		default:
			t.Fatalf("unexpected runner args: %v", args)
			return 1, nil
		}
	}})
	d.aliasCache = deps
	useFakeDependencyExport(t, d, `[{"uuid":"dep-uuid","description":"Dep","status":"pending","priority":"M","tags":[],"urgency":0,"depends":[]}]`)

	var stdout, stderr bytes.Buffer
	code, _ := d.Dispatch(context.Background(), []string{"start", "main-uuid"}, &bytes.Buffer{}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("start code = %d, want 1", code)
	}
	if startCalls != 0 {
		t.Fatalf("task start ran %d times, want 0", startCalls)
	}
	if !strings.Contains(stderr.String(), "cannot start until all dependencies are completed") {
		t.Fatalf("stderr = %q, want dependency gate message", stderr.String())
	}
	if !strings.Contains(stderr.String(), "1 (pending)") {
		t.Fatalf("stderr should name incomplete dependency with alias and status: %q", stderr.String())
	}
}

func TestHandleStart_AllowedWhenDependencyCompleted(t *testing.T) {
	dir := t.TempDir()
	fixedNow := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &fixedNow)

	writeTaskAliasCacheForTest(t, taskAliasCache{
		NextID: 2,
		Entries: []taskAliasCacheEntry{
			{UUID: "main-uuid", Alias: "0", CreatedAt: fixedNow},
			{UUID: "dep-uuid", Alias: "1", CreatedAt: fixedNow},
		},
	}, deps)

	d := NewDispatcher(&spyRunner{runFn: func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
		switch {
		case len(args) == 2 && args[0] == "uuid:main-uuid" && args[1] == "export":
			_, _ = io.WriteString(stdout, `[{"uuid":"main-uuid","description":"Main","status":"pending","priority":"M","tags":[],"urgency":0,"depends":["dep-uuid"]}]`)
			return 0, nil
		case len(args) == 2 && args[0] == "uuid:main-uuid" && args[1] == "start":
			return 0, nil
		default:
			t.Fatalf("unexpected runner args: %v", args)
			return 1, nil
		}
	}})
	d.aliasCache = deps
	useFakeDependencyExport(t, d, `[{"uuid":"dep-uuid","description":"Dep","status":"completed","priority":"M","tags":[],"urgency":0,"depends":[]}]`)

	var stdout, stderr bytes.Buffer
	code, _ := d.Dispatch(context.Background(), []string{"start", "main-uuid"}, &bytes.Buffer{}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("start code = %d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "ok 0") {
		t.Fatalf("stdout = %q, want ok + alias", stdout.String())
	}
}

func TestHandleStart_CompletedStatusIsCaseInsensitive(t *testing.T) {
	dir := t.TempDir()
	fixedNow := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &fixedNow)

	writeTaskAliasCacheForTest(t, taskAliasCache{
		NextID: 2,
		Entries: []taskAliasCacheEntry{
			{UUID: "main-uuid", Alias: "0", CreatedAt: fixedNow},
			{UUID: "dep-uuid", Alias: "1", CreatedAt: fixedNow},
		},
	}, deps)

	d := NewDispatcher(&spyRunner{runFn: func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
		switch {
		case len(args) == 2 && args[0] == "uuid:main-uuid" && args[1] == "export":
			_, _ = io.WriteString(stdout, `[{"uuid":"main-uuid","description":"Main","status":"pending","priority":"M","tags":[],"urgency":0,"depends":["dep-uuid"]}]`)
			return 0, nil
		case len(args) == 2 && args[0] == "uuid:main-uuid" && args[1] == "start":
			return 0, nil
		default:
			t.Fatalf("unexpected runner args: %v", args)
			return 1, nil
		}
	}})
	d.aliasCache = deps
	useFakeDependencyExport(t, d, `[{"uuid":"dep-uuid","description":"Dep","status":"COMPLETED","priority":"M","tags":[],"urgency":0,"depends":[]}]`)

	var stdout, stderr bytes.Buffer
	code, _ := d.Dispatch(context.Background(), []string{"start", "main-uuid"}, &bytes.Buffer{}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("start code = %d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "ok 0") {
		t.Fatalf("stdout = %q, want ok + alias", stdout.String())
	}
}

// useFakeDependencyExport answers the unscoped dependency export that ask
// start runs against the task binary directly.
func useFakeDependencyExport(t *testing.T, d *Dispatcher, export string) {
	t.Helper()
	d.findTaskBinary = func() (string, error) { return "task", nil }
	d.runTaskCommand = func(_ context.Context, _ string, args []string, _ io.Reader, stdout, _ io.Writer) error {
		want := []string{"rc.verbose=nothing", "(", "uuid:dep-uuid", ")", "export"}
		if strings.Join(args, " ") != strings.Join(want, " ") {
			t.Fatalf("dependency export args = %v, want %v", args, want)
		}
		_, _ = io.WriteString(stdout, export)
		return nil
	}
}

func TestUUIDExportArgs_Multiple(t *testing.T) {
	got := strings.Join(uuidExportArgs([]string{"a", "b"}), " ")
	if got != "rc.verbose=nothing ( uuid:a or uuid:b ) export" {
		t.Fatalf("uuidExportArgs = %q", got)
	}
}

func TestHandleStart_DependencyOutsideScopeAndMissing(t *testing.T) {
	dir := t.TempDir()
	fixedNow := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	deps := testTaskAliasCacheDeps(dir, &fixedNow)
	var exports int
	d := NewDispatcher(&spyRunner{runFn: func(_ context.Context, args []string, _ io.Reader, stdout, _ io.Writer) (int, error) {
		if len(args) == 2 && args[0] == "uuid:main-uuid" && args[1] == "export" {
			_, _ = io.WriteString(stdout, `[{"uuid":"main-uuid","description":"Main","status":"pending","depends":["d1","d2"]}]`)
			return 0, nil
		}
		t.Fatalf("unexpected scoped runner args: %v", args)
		return 1, nil
	}})
	d.aliasCache = deps
	d.findTaskBinary = func() (string, error) { return "task", nil }
	d.runTaskCommand = func(_ context.Context, _ string, _ []string, _ io.Reader, stdout, _ io.Writer) error {
		exports++
		_, _ = io.WriteString(stdout, `[{"uuid":"d1","status":"completed"}]`)
		return nil
	}
	var stdout, stderr bytes.Buffer
	code, _ := d.Dispatch(context.Background(), []string{"start", "main-uuid"}, &bytes.Buffer{}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "dependency task not found") {
		t.Fatalf("code = %d stderr = %q, want missing dependency error", code, stderr.String())
	}
	if exports != 1 {
		t.Fatalf("dependency exports = %d, want 1", exports)
	}
}
