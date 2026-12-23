package askcli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExecutorRun_MemoizesBinaryAndRepoContext(t *testing.T) {
	repo := fakeHexaiRepoDir(t)
	var finds, detects int
	exec_ := Executor{
		commandName: "ask",
		findBinary: func() (string, error) {
			finds++
			return "/usr/bin/task", nil
		},
		detectRepoContext: func(context.Context) (repoContext, error) {
			detects++
			return repoContext{topLevel: repo, commonDir: filepath.Join(repo, ".git")}, nil
		},
		getWorkingDir: fixedWorkingDir(repo),
		runCommand:    func(context.Context, string, []string, io.Reader, io.Writer, io.Writer) error { return nil },
		memo:          &executorMemo{},
	}
	for range 3 {
		if code, err := exec_.Run(context.Background(), []string{"list"}, nil, io.Discard, io.Discard); code != 0 || err != nil {
			t.Fatalf("Run = %d, %v", code, err)
		}
	}
	if finds != 1 || detects != 1 {
		t.Fatalf("findBinary calls = %d, detect calls = %d; want 1 each", finds, detects)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", askRepoLockFile)); err != nil {
		t.Fatalf("lock file not created in detected common dir: %v", err)
	}
}

func TestExecutorMemo_DoesNotCacheCancelledDetection(t *testing.T) {
	memo := &executorMemo{}
	calls := 0
	detect := func(ctx context.Context) (repoContext, error) {
		calls++
		if ctx.Err() != nil {
			return repoContext{}, ctx.Err()
		}
		return repoContext{topLevel: "/r"}, nil
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := memo.repoContext(cancelled, detect); err == nil {
		t.Fatal("expected error for cancelled context")
	}
	repo, err := memo.repoContext(context.Background(), detect)
	if err != nil || repo.topLevel != "/r" {
		t.Fatalf("repoContext = %+v, %v", repo, err)
	}
	_, _ = memo.repoContext(context.Background(), detect)
	if calls != 2 {
		t.Fatalf("detect calls = %d, want 2", calls)
	}
}

func TestExecutorRun_ReturnsStartError(t *testing.T) {
	repo := fakeHexaiRepoDir(t)
	exec_ := Executor{
		commandName:    "ask",
		findBinary:     func() (string, error) { return "/usr/bin/task", nil },
		detectRepoRoot: func(context.Context) (string, error) { return repo, nil },
		getWorkingDir:  fixedWorkingDir(repo),
		runCommand: func(context.Context, string, []string, io.Reader, io.Writer, io.Writer) error {
			return errors.New("exec: no such file")
		},
	}
	code, err := exec_.Run(context.Background(), []string{"list"}, nil, io.Discard, io.Discard)
	if code != 1 || err == nil || !strings.Contains(err.Error(), "failed to run Taskwarrior") {
		t.Fatalf("Run = %d, %v; want 1 and a start error", code, err)
	}
}

func TestDetectGitRepoContext_LinkedWorktree(t *testing.T) {
	repo, worktree := initRepoWithWorktree(t)
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_QUARANTINE_PATH"} {
		if _, ok := os.LookupEnv(key); ok {
			t.Skipf("%s is set; detection falls back by design", key)
		}
	}
	t.Chdir(filepath.Join(worktree, "sub"))
	got, err := detectGitRepoContext(context.Background())
	if err != nil {
		t.Fatalf("detectGitRepoContext: %v", err)
	}
	if canonicalPath(got.topLevel) != worktree {
		t.Fatalf("topLevel = %q, want %q", got.topLevel, worktree)
	}
	if want := filepath.Join(repo, ".git"); got.commonDir != want {
		t.Fatalf("commonDir = %q, want %q", got.commonDir, want)
	}
	if root := mainWorktreeRootFromCommonDir(got.topLevel, got.commonDir); root != repo {
		t.Fatalf("main worktree root = %q, want %q", root, repo)
	}
}

func TestDetectGitRepoContext_OutsideRepo(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(mustGetwd(t)))
	if _, err := detectGitRepoContext(context.Background()); err == nil {
		t.Fatal("expected error outside a git repository")
	}
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return wd
}

func TestAbsoluteCommonDir(t *testing.T) {
	base := canonicalPath(t.TempDir())
	if err := os.MkdirAll(filepath.Join(base, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(base, "sub")
	getwd := fixedWorkingDir(sub)
	if got := absoluteCommonDir("../.git", getwd); got != filepath.Join(base, ".git") {
		t.Fatalf("relative = %q", got)
	}
	if got := absoluteCommonDir(filepath.Join(base, ".git"), getwd); got != filepath.Join(base, ".git") {
		t.Fatalf("absolute = %q", got)
	}
	if got := absoluteCommonDir("missing", getwd); got != "" {
		t.Fatalf("missing dir = %q, want empty", got)
	}
	if got := absoluteCommonDir("", getwd); got != "" {
		t.Fatalf("empty = %q, want empty", got)
	}
	failing := func() (string, error) { return "", errors.New("no cwd") }
	if got := absoluteCommonDir(".git", failing); got != "" {
		t.Fatalf("cwd failure = %q, want empty", got)
	}
}

func TestHasGitOverrideEnv(t *testing.T) {
	if hasGitOverrideEnv([]string{"HOME=/h", "PATH=/bin"}) {
		t.Fatal("unexpected override")
	}
	if !hasGitOverrideEnv([]string{"HOME=/h", "GIT_DIR=/x"}) {
		t.Fatal("GIT_DIR not detected")
	}
}

func TestAcquireAskRepoLockIn_TimesOutNamingHolder(t *testing.T) {
	dir := t.TempDir()
	unlock, err := acquireAskRepoLockIn(context.Background(), dir)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	defer func() { _ = unlock() }()
	old := askRepoLockTimeout
	askRepoLockTimeout = 30 * time.Millisecond
	defer func() { askRepoLockTimeout = old }()

	// flock is per open file description, so a second descriptor in the
	// same process contends like another process would.
	_, err = acquireAskRepoLockIn(context.Background(), dir)
	if err == nil || !strings.Contains(err.Error(), "timed out") || !strings.Contains(err.Error(), "pid ") {
		t.Fatalf("second acquire err = %v, want timeout naming holder pid", err)
	}
}

func TestDescribeAskLockHolder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lock")
	if got := describeAskLockHolder(path); got != "unknown process" {
		t.Fatalf("missing = %q", got)
	}
	for content, want := range map[string]string{"": "unknown process", "42\n": "pid 42", "42\nask\n": "pid 42 (ask)"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := describeAskLockHolder(path); got != want {
			t.Fatalf("describeAskLockHolder(%q) = %q, want %q", content, got, want)
		}
	}
}

func TestRunWriteStep_PrintsDiagnosticsOnFailure(t *testing.T) {
	d := NewDispatcher(&spyRunner{runFn: func(_ context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) (int, error) {
		switch args[0] {
		case "stderr":
			_, _ = io.WriteString(stderr, "Task not modified.")
		case "stdout":
			_, _ = io.WriteString(stdout, "only stdout\n")
		}
		return 2, nil
	}})
	cases := []struct {
		arg   string
		quiet bool
		want  string
	}{
		{"stderr", false, "Task not modified.\n"},
		{"stdout", false, "only stdout\n"},
		{"stderr", true, ""},
		{"silent", false, ""},
	}
	for _, tc := range cases {
		var stderr bytes.Buffer
		code, _ := d.runWriteStep(context.Background(), []string{tc.arg}, nil, &stderr, tc.quiet)
		if code != 2 || stderr.String() != tc.want {
			t.Fatalf("runWriteStep(%s, quiet=%v) = %d, stderr %q; want 2, %q", tc.arg, tc.quiet, code, stderr.String(), tc.want)
		}
	}
}
