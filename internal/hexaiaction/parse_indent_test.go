package hexaiaction

import (
	"strings"
	"testing"
)

func TestParseInputPreservesFirstLineIndentation(t *testing.T) {
	parts, err := ParseInput(strings.NewReader("\n\n\tif x {\n\t\ty()\n\t}\n\n"))
	if err != nil {
		t.Fatal(err)
	}
	if parts.Selection != "\tif x {\n\t\ty()\n\t}" {
		t.Fatalf("selection = %q", parts.Selection)
	}
	parts, _ = ParseInput(strings.NewReader("Diagnostics:\nE1\n\n  \n    indented\n"))
	if parts.Selection != "    indented" || len(parts.Diagnostics) != 1 {
		t.Fatalf("parts = %+v", parts)
	}
	if got := trimBlankLines(" \t\n  \n"); got != "" {
		t.Fatalf("blank input = %q", got)
	}
}
