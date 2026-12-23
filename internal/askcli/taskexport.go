package askcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// TaskExport mirrors the JSON structure returned by Taskwarrior export commands.
type TaskExport struct {
	UUID        string   `json:"uuid"`
	Project     string   `json:"project,omitempty"`
	Description string   `json:"description"`
	Status      string   `json:"status"`
	Priority    string   `json:"priority"`
	Tags        []string `json:"tags"`
	Start       string   `json:"start,omitempty"`
	Due         string   `json:"due,omitempty"`
	Urgency     float64  `json:"urgency"`
	Depends     []string `json:"depends"`
	Annotations []struct {
		Description string `json:"description"`
		Entry       string `json:"entry"`
	} `json:"annotations"`
}

// ParseTaskExport decodes Taskwarrior JSON from the supplied reader. A
// *bytes.Buffer (what every caller collects command output in) is decoded in
// place without copying; its contents are consumed.
func ParseTaskExport(r io.Reader) ([]TaskExport, error) {
	data, err := readTaskExportData(r)
	if err != nil {
		return nil, fmt.Errorf("failed to read task export data: %w", err)
	}
	var tasks []TaskExport
	if err := json.Unmarshal(data, &tasks); err != nil {
		return nil, fmt.Errorf("failed to parse task export JSON: %w", err)
	}
	return tasks, nil
}

func readTaskExportData(r io.Reader) ([]byte, error) {
	if buf, ok := r.(*bytes.Buffer); ok {
		data := buf.Bytes()
		buf.Reset()
		return data, nil
	}
	return io.ReadAll(r)
}

type taskExportWithID struct {
	ID string `json:"id,omitempty"`
	TaskExport
}

func withTaskIDs(tasks []TaskExport, aliases map[string]string) []taskExportWithID {
	withIDs := make([]taskExportWithID, len(tasks))
	for i := range withIDs {
		withIDs[i] = taskExportWithID{
			ID:         displayTaskAlias(tasks[i].UUID, aliases),
			TaskExport: tasks[i],
		}
	}
	return withIDs
}
