//go:build mage

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMissingCoverageHint(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", dir) // Fail the refresh without clearing the Go test cache.
	out, err := os.Create("output")
	if err != nil {
		t.Fatal(err)
	}
	stdout, printed := os.Stdout, coveragePrinted
	t.Cleanup(func() {
		os.Stdout, coveragePrinted = stdout, printed
	})
	os.Stdout, coveragePrinted = out, make(chan struct{}, 1)
	printCoverage()
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("output")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "No coverage profile found (run 'mage coverage').") {
		t.Fatalf("expected only 'mage coverage' in the missing profile hint, got:\n%s", data)
	}
}

func TestCoverageExceptions(t *testing.T) {
	t.Setenv("HEXAI_COVER_EXCEPT", " /generated/ , , /examples/ ")
	want := []string{"/cmd/", "/generated/", "/examples/"}
	if got := coverageExceptions(); !slices.Equal(got, want) {
		t.Fatalf("coverage exceptions %q, want %q", got, want)
	}
}

func TestCoverCheck(t *testing.T) {
	const function = "func Value() int { return 1 }"
	for _, tc := range []struct {
		name, source, test, diagnostic string
		wantFailure                    bool
	}{
		{"failed assertion", function, `Value(); t.Fatal("wrong value")`, "wrong value", true},
		{"compile error", function, "Missing()", "undefined: Missing", true},
		{"no statements", "const Value = 1", "_ = Value", "no statements, skipped", false},
		{"covered", function, "Value()", "100.0%", false},
		{"uncovered", function, "", "below threshold", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, contents := range map[string]string{
				"go.mod":        "module example.org/check\n\ngo 1.26\n",
				"value.go":      "package check\n" + tc.source,
				"value_test.go": "package check\nimport \"testing\"\nfunc TestValue(t *testing.T) {" + tc.test + "}",
			} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("go", "run", "github.com/magefile/mage", "-w", dir, "coverCheck")
			cmd.Env = append(os.Environ(), "HEXAI_COVER_EXCEPT=", "GOWORK=off")
			out, err := cmd.CombinedOutput()
			if (err != nil) != tc.wantFailure {
				t.Fatalf("coverCheck returned %v, want failure=%t\n%s", err, tc.wantFailure, out)
			}
			if !strings.Contains(string(out), "example.org/check") || !strings.Contains(string(out), tc.diagnostic) {
				t.Fatalf("expected package and %q in output\n%s", tc.diagnostic, out)
			}
		})
	}
}
