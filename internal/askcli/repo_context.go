package askcli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// repoContext is what Executor.Run needs to know about the current checkout.
type repoContext struct {
	// topLevel is the working tree root (git rev-parse --show-toplevel).
	topLevel string
	// commonDir is the repository's shared git directory. It is empty when it
	// was not detected together with topLevel; callers then resolve it lazily.
	commonDir string
}

type repoContextDetector func(context.Context) (repoContext, error)

// executorMemo caches per-process lookups shared by every Run of an Executor.
// Commands such as ask done or ask start chain several Runs; without the memo
// each one would repeat the PATH lookup and spawn git again. Executor has a
// value receiver, so the memo is held by pointer and guarded by a mutex.
type executorMemo struct {
	mu sync.Mutex

	taskDone bool
	taskPath string
	taskErr  error

	repoDone bool
	repo     repoContext
	repoErr  error
}

// taskBinary returns find's result, computing it at most once.
func (m *executorMemo) taskBinary(find binaryFinder) (string, error) {
	if m == nil {
		return find()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.taskDone {
		m.taskPath, m.taskErr = find()
		m.taskDone = true
	}
	return m.taskPath, m.taskErr
}

// repoContext returns detect's result, computing it at most once. A result
// produced while ctx was already cancelled is not cached, so a later Run with
// a live context retries.
func (m *executorMemo) repoContext(ctx context.Context, detect repoContextDetector) (repoContext, error) {
	if m == nil {
		return detect(ctx)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.repoDone {
		return m.repo, m.repoErr
	}
	repo, err := detect(ctx)
	if ctx.Err() == nil {
		m.repo, m.repoErr, m.repoDone = repo, err, true
	}
	return repo, err
}

// repoContextFromRoot adapts a toplevel-only detector; commonDir stays empty.
func repoContextFromRoot(detect repoTopLevelDetector) repoContextDetector {
	return func(ctx context.Context) (repoContext, error) {
		root, err := detect(ctx)
		return repoContext{topLevel: root}, err
	}
}

// detectGitRepoContext asks git for the toplevel and the common git directory
// in a single process. The common directory is only trusted when no GIT_*
// override variable is set, since the lock and project-root logic resolve it
// for the working tree with those variables scrubbed.
func detectGitRepoContext(ctx context.Context) (repoContext, error) {
	out, err := exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel", "--git-common-dir").Output()
	if err != nil {
		return repoContext{}, fmt.Errorf("must be run inside a git repository so project name can be derived")
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	root := strings.TrimSpace(lines[0])
	if root == "" {
		return repoContext{}, fmt.Errorf("git returned an empty repository root")
	}
	repo := repoContext{topLevel: root}
	if len(lines) > 1 && !hasGitOverrideEnv(os.Environ()) {
		repo.commonDir = absoluteCommonDir(strings.TrimSpace(lines[1]), os.Getwd)
	}
	return repo, nil
}

// absoluteCommonDir resolves git's --git-common-dir output, which is relative
// to the working directory, and returns "" unless it names a directory.
func absoluteCommonDir(dir string, getwd workingDirectory) string {
	if dir == "" {
		return ""
	}
	if !filepath.IsAbs(dir) {
		cwd, err := getwd()
		if err != nil {
			return ""
		}
		// Resolve symlinks first so ".." segments follow the physical tree,
		// as git computed them.
		dir = filepath.Join(canonicalPath(cwd), dir)
	}
	dir = filepath.Clean(dir)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

func hasGitOverrideEnv(environ []string) bool {
	return len(scrubGitOverrideEnv(environ)) != len(environ)
}

// mainWorktreeRootFromCommonDir is mainWorktreeRoot with the common directory
// already known.
func mainWorktreeRootFromCommonDir(gitRoot, commonDir string) string {
	if strings.TrimSpace(gitRoot) == "" || filepath.Base(commonDir) != ".git" {
		return gitRoot
	}
	return filepath.Dir(commonDir)
}
