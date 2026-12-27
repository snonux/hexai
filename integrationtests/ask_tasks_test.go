//go:build integration

package integrationtests

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uuid, err := createTask(ctx, "integration test task for add")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid)

	tasks := listTasksWithTag(ctx, "integrationtest")
	found := false
	for _, task := range tasks {
		if task.UUID == uuid {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("task %s not found in export", uuid)
	}
}

// TestAddReturnsAlias verifies that ask add outputs the human-facing alias ID in its creation message.
func TestAddReturnsAlias(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	stdout, _, code := runAsk(ctx, []string{"add", "+integrationtest", "uuid format check"})
	if code != 0 {
		t.Fatalf("ask add failed with code %d", code)
	}
	rawOutput := strings.TrimSpace(stdout.String())
	id := extractTaskIDFromAddOutput(rawOutput)
	uuid, err := findTaskUUIDByDescription(ctx, "uuid format check")
	if err != nil {
		t.Fatalf("failed to resolve created task UUID: %v", err)
	}
	defer deleteTask(ctx, uuid)

	info, err := getTaskInfoJSON(ctx, "", id)
	if err != nil {
		t.Fatal(err)
	}

	if id == "" {
		t.Fatal("ask add returned an empty task ID")
	}
	if rawOutput != "created task "+id {
		t.Fatalf("ask add output = %q, want %q", rawOutput, "created task "+id)
	}
	if uuidFormatRx.MatchString(id) {
		t.Fatalf("ask add output %q leaked a UUID, want alias ID", id)
	}
	if info.ID != id {
		t.Fatalf("ask info ID = %q, want %q", info.ID, id)
	}
	if info.UUID != uuid {
		t.Fatalf("ask info UUID = %q, want %q", info.UUID, uuid)
	}
}

func TestAddWithDependsModifier(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	dep1UUID, err := createTask(ctx, "integration test add depends target one")
	if err != nil {
		t.Fatalf("failed to create first dependency task: %v", err)
	}
	defer deleteTask(ctx, dep1UUID)

	dep2UUID, err := createTask(ctx, "integration test add depends target two")
	if err != nil {
		t.Fatalf("failed to create second dependency task: %v", err)
	}
	defer deleteTask(ctx, dep2UUID)

	dep1Alias := mustTaskAlias(t, ctx, dep1UUID)
	dep2Alias := mustTaskAlias(t, ctx, dep2UUID)

	stdout, stderr, code := runAsk(ctx, []string{
		"add",
		"+integrationtest",
		"depends:" + dep1Alias + "," + dep2Alias,
		"integration", "test", "task", "with", "inline", "depends",
	})
	if code != 0 {
		t.Fatalf("ask add with depends modifier failed with code %d: stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	uuid, err := findTaskUUIDByDescription(ctx, "integration test task with inline depends")
	if err != nil {
		t.Fatalf("failed to resolve created task UUID: %v", err)
	}
	defer deleteTask(ctx, uuid)

	info, err := getTaskInfoJSON(ctx, "", uuid)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{dep1UUID, dep2UUID}
	slices.Sort(want)
	slices.Sort(info.Depends)
	if !slices.Equal(info.Depends, want) {
		t.Fatalf("dependency UUIDs = %v, want %v", info.Depends, want)
	}
	assertDependencyAliases(t, ctx, uuid, dep1Alias, dep2Alias)
}

func TestList(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cacheRoot := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheRoot)

	uuid, err := createTask(ctx, "integration test task for list")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid)

	stdout, _, code := runAsk(ctx, []string{"list"})
	if code != 0 {
		t.Fatalf("list failed with code %d: %s", code, stdout.String())
	}
	alias := mustTaskAlias(t, ctx, uuid)
	if !strings.Contains(stdout.String(), alias) {
		t.Errorf("list output does not contain expected alias %q", alias)
	}
	if strings.Contains(stdout.String(), uuid) {
		t.Errorf("list output should not contain raw UUID %s", uuid)
	}
	if !strings.Contains(stdout.String(), "integration test task for list") {
		t.Errorf("list output does not contain expected task description")
	}
}

func TestAll(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uuid, err := createTask(ctx, "integration test task for all")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid)

	stdout, _, code := runAsk(ctx, []string{"all"})
	if code != 0 {
		t.Fatalf("all failed with code %d: %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "integration test task for all") {
		t.Errorf("all output does not contain expected task description")
	}
}

func TestReady(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uuid, err := createTask(ctx, "integration test task for ready")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid)

	stdout, _, code := runAsk(ctx, []string{"ready"})
	if code != 0 {
		t.Fatalf("ready failed with code %d: %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "integration test task for ready") {
		t.Errorf("ready output does not contain expected task description")
	}
}

func TestInfo(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	unsetTestEnv(t, "HEXAI_DEBUG")

	uuid, err := createTask(ctx, "integration test task for info")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid)

	ti, ok := getTaskInfoFast(ctx, uuid)
	if !ok {
		t.Fatalf("info failed or returned no output")
	}
	if ti.ID == "" {
		t.Errorf("info output missing alias ID")
	}
	if !strings.Contains(ti.Description, "integration test task for info") {
		t.Errorf("info description mismatch: %s", ti.Description)
	}

	aliasOutput, ok := getTaskInfoRaw(ctx, ti.ID)
	if !ok {
		t.Fatalf("info by alias failed")
	}
	if !strings.Contains(aliasOutput, "ID:          "+ti.ID) {
		t.Errorf("info by alias output missing alias line: %s", aliasOutput)
	}
	if strings.Contains(aliasOutput, "UUID:") || strings.Contains(aliasOutput, uuid) {
		t.Errorf("info by alias output leaked uuid in default mode: %s", aliasOutput)
	}
}

func TestInfoShowsAllDependencies(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	dependency1, err := createTask(ctx, "integration test info dependency one")
	if err != nil {
		t.Fatalf("failed to create first dependency task: %v", err)
	}
	defer deleteTask(ctx, dependency1)

	dependency2, err := createTask(ctx, "integration test info dependency two")
	if err != nil {
		t.Fatalf("failed to create second dependency task: %v", err)
	}
	defer deleteTask(ctx, dependency2)

	dependent, err := createTask(ctx, "integration test task for info dependencies")
	if err != nil {
		t.Fatalf("failed to create dependent task: %v", err)
	}
	defer deleteTask(ctx, dependent)

	if stdout, stderr, code := runAsk(ctx, []string{"dep", "add", dependent, dependency2}); code != 0 {
		t.Fatalf("dep add for second dependency failed with code %d: stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if stdout, stderr, code := runAsk(ctx, []string{"dep", "add", dependent, dependency1}); code != 0 {
		t.Fatalf("dep add for first dependency failed with code %d: stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	alias1 := mustTaskAlias(t, ctx, dependency1)
	alias2 := mustTaskAlias(t, ctx, dependency2)
	assertDependencyAliases(t, ctx, dependent, alias1, alias2)
}

func assertDependencyAliases(t *testing.T, ctx context.Context, dependent string, wantDepends ...string) {
	t.Helper()
	ti, ok := getTaskInfoFast(ctx, dependent)
	if !ok {
		t.Fatalf("info failed for task with dependencies")
	}
	slices.Sort(wantDepends)
	if !slices.Equal(ti.Depends, wantDepends) {
		t.Fatalf("info dependencies = %+v, want %+v", ti.Depends, wantDepends)
	}
}

func TestAnnotate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uuid, err := createTask(ctx, "integration test task for annotate")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid)

	note := "this is a test annotation"
	stdout, _, code := runAsk(ctx, []string{"annotate", uuid, note})
	if code != 0 {
		t.Fatalf("annotate failed with code %d: %s", code, stdout.String())
	}

	raw, ok := getTaskInfoRaw(ctx, uuid)
	if !ok {
		t.Fatalf("could not get task info after annotate")
	}
	if !strings.Contains(raw, note) {
		t.Errorf("annotation text %q not found in task info output:\n%s", note, raw)
	}
}

func TestStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uuid, err := createTask(ctx, "integration test task for start")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid)

	stdout, _, code := runAsk(ctx, []string{"start", uuid})
	if code != 0 {
		t.Fatalf("start failed with code %d: %s", code, stdout.String())
	}

	ti, ok := getTaskInfoFast(ctx, uuid)
	if !ok {
		t.Fatalf("could not get task info after start")
	}
	if ti.Started != "yes" {
		t.Errorf("task started state = %q, want yes", ti.Started)
	}
	if ti.StartTime == "" {
		t.Errorf("task start time is empty after start")
	}
}

func TestStartBlockedUntilDependenciesCompleted(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	dep, err := createTask(ctx, "integration test dependency for start gate")
	if err != nil {
		t.Fatalf("failed to create dependency task: %v", err)
	}
	defer deleteTask(ctx, dep)

	dependent, err := createTask(ctx, "integration test dependent for start gate")
	if err != nil {
		t.Fatalf("failed to create dependent task: %v", err)
	}
	defer deleteTask(ctx, dependent)

	if _, stderr, code := runAsk(ctx, []string{"dep", "add", dependent, dep}); code != 0 {
		t.Fatalf("dep add failed with code %d: stderr=%s", code, stderr.String())
	}

	_, stderr, code := runAsk(ctx, []string{"start", dependent})
	if code == 0 {
		t.Fatalf("start should fail when a dependency is not completed")
	}
	if !strings.Contains(stderr.String(), "cannot start until all dependencies are completed") {
		t.Fatalf("stderr = %q, want dependency gate message", stderr.String())
	}

	if _, stderr, code := runAsk(ctx, []string{"done", dep}); code != 0 {
		t.Fatalf("done on dependency failed with code %d: stderr=%s", code, stderr.String())
	}

	stdout, stderr, code := runAsk(ctx, []string{"start", dependent})
	if code != 0 {
		t.Fatalf("start should succeed after dependency is completed: code=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "ok ") {
		t.Fatalf("start stdout = %q, want success line", stdout.String())
	}

	ti, ok := getTaskInfoFast(ctx, dependent)
	if !ok {
		t.Fatalf("could not get task info after start")
	}
	if ti.Started != "yes" {
		t.Errorf("task started state = %q, want yes", ti.Started)
	}
}

func TestStop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uuid, err := createTask(ctx, "integration test task for stop")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid)

	runAsk(ctx, []string{"start", uuid})

	stdout, _, code := runAsk(ctx, []string{"stop", uuid})
	if code != 0 {
		t.Fatalf("stop failed with code %d: %s", code, stdout.String())
	}

	ti, ok := getTaskInfoFast(ctx, uuid)
	if !ok {
		t.Fatalf("could not get task info after stop")
	}
	if ti.Started != "no" {
		t.Errorf("task started state = %q, want no", ti.Started)
	}
	if ti.StartTime != "" {
		t.Errorf("task start time should be empty after stop: %s", ti.StartTime)
	}
}

func TestDone(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uuid, err := createTask(ctx, "integration test task for done")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	stdout, _, code := runAsk(ctx, []string{"done", uuid})
	if code != 0 {
		t.Fatalf("done failed with code %d: %s", code, stdout.String())
	}

	ti, ok := getTaskInfoFast(ctx, uuid)
	if !ok {
		t.Fatalf("could not get task info after done")
	}
	if strings.ToLower(ti.Status) != "completed" {
		t.Errorf("task status = %s, want completed", ti.Status)
	}

	deleteTask(ctx, uuid)
}

func TestPriority(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uuid, err := createTask(ctx, "integration test task for priority")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid)

	stdout, _, code := runAsk(ctx, []string{"priority", uuid, "H"})
	if code != 0 {
		t.Fatalf("priority failed with code %d: %s", code, stdout.String())
	}

	ti, ok := getTaskInfoFast(ctx, uuid)
	if !ok {
		t.Fatalf("could not get task info after priority")
	}
	if ti.Priority != "H" {
		t.Errorf("task priority = %s, want H", ti.Priority)
	}
}

func TestTag(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uuid, err := createTask(ctx, "integration test task for tag")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid)

	stdout, _, code := runAsk(ctx, []string{"tag", uuid, "+cli"})
	if code != 0 {
		t.Fatalf("tag add failed with code %d: %s", code, stdout.String())
	}

	ti, ok := getTaskInfoFast(ctx, uuid)
	if !ok {
		t.Fatalf("could not get task info after tag")
	}
	found := false
	for _, tg := range ti.Tags {
		if tg == "cli" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("tag cli not found on task: %+v", ti.Tags)
	}

	runAsk(ctx, []string{"tag", uuid, "-cli"})

	ti2, _ := getTaskInfoFast(ctx, uuid)
	for _, tg := range ti2.Tags {
		if tg == "cli" {
			t.Errorf("tag cli should have been removed")
			break
		}
	}
}

func TestDepAdd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uuid1, err := createTask(ctx, "integration test dep target")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid1)

	uuid2, err := createTask(ctx, "integration test dep dependent")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid2)

	stdout, _, code := runAsk(ctx, []string{"dep", "add", uuid2, uuid1})
	if code != 0 {
		t.Fatalf("dep add failed with code %d: %s", code, stdout.String())
	}

	tasks := listTasksWithTag(ctx, "integrationtest")
	for _, task := range tasks {
		if task.UUID == uuid2 {
			found := false
			for _, dep := range task.Depends {
				if dep == uuid1 {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("dependency %s not found on task", uuid1)
			}
			break
		}
	}
}

func TestDepList(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	uuid1, err := createTask(ctx, "integration test dep list target")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid1)

	uuid2, err := createTask(ctx, "integration test dep list dependent")
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	defer deleteTask(ctx, uuid2)

	runAsk(ctx, []string{"dep", "add", uuid2, uuid1})

	stdout, _, code := runAsk(ctx, []string{"dep", "list", uuid2})
	if code != 0 {
		t.Fatalf("dep list failed with code %d: %s", code, stdout.String())
	}
	alias1 := mustTaskAlias(t, ctx, uuid1)
	if !strings.Contains(stdout.String(), alias1) {
		t.Errorf("dep list output does not contain target alias %q: %s", alias1, stdout.String())
	}
	if strings.Contains(stdout.String(), uuid1) {
		t.Errorf("dep list output should not contain raw target uuid %s: %s", uuid1, stdout.String())
	}
}
