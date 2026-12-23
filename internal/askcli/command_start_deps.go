package askcli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
)

// verifyDependenciesCompletedForStart returns 0 if every dependency is completed,
// or 1 after writing an error to stderr when the task must not be started yet.
func (d *Dispatcher) verifyDependenciesCompletedForStart(ctx context.Context, task TaskExport, stderr io.Writer) int {
	if len(task.Depends) == 0 {
		return 0
	}
	aliases, err := d.aliasCache.withDefaults().ensureTaskAliasesForUUIDs(task.Depends)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: failed to load task aliases: %v\n", err)
		return 1
	}
	depTasks, err := d.exportTasksByUUID(ctx, task.Depends, stderr)
	if err != nil {
		writeInfoError(stderr, err)
		return 1
	}
	byUUID := make(map[string]TaskExport, len(depTasks))
	for _, dep := range depTasks {
		byUUID[dep.UUID] = dep
	}
	var incomplete []string
	for _, depUUID := range task.Depends {
		dep, ok := byUUID[depUUID]
		if !ok {
			_, _ = fmt.Fprintf(stderr, "error: dependency task not found (%s)\n", displayTaskAlias(depUUID, aliases))
			return 1
		}
		if !strings.EqualFold(strings.TrimSpace(dep.Status), "completed") {
			incomplete = append(incomplete, fmt.Sprintf("%s (%s)", displayTaskAlias(depUUID, aliases), dep.Status))
		}
	}
	if len(incomplete) > 0 {
		_, _ = fmt.Fprintf(stderr, "error: cannot start until all dependencies are completed; incomplete: %s\n",
			strings.Join(incomplete, ", "))
		return 1
	}
	return 0
}

// exportTasksByUUID exports the given tasks with a single Taskwarrior call
// that bypasses the project and agent scope: a dependency may belong to
// another project or to the other scope, and must still be checked.
func (d *Dispatcher) exportTasksByUUID(ctx context.Context, uuids []string, stderr io.Writer) ([]TaskExport, error) {
	taskPath, err := d.projectTaskBinary()()
	if err != nil {
		return nil, fmt.Errorf("task binary lookup failed: %w", err)
	}
	var outBuf bytes.Buffer
	if err := d.projectTaskCommand()(ctx, taskPath, uuidExportArgs(uuids), nil, &outBuf, stderr); err != nil {
		return nil, fmt.Errorf("dependency export failed: %w", err)
	}
	return ParseTaskExport(&outBuf)
}

// uuidExportArgs builds "rc.verbose=nothing ( uuid:a or uuid:b … ) export".
func uuidExportArgs(uuids []string) []string {
	args := make([]string, 0, 2*len(uuids)+4)
	args = append(args, "rc.verbose=nothing", "(")
	for i, uuid := range uuids {
		if i > 0 {
			args = append(args, "or")
		}
		args = append(args, "uuid:"+uuid)
	}
	return append(args, ")", "export")
}
