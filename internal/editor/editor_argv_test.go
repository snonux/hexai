package editor

import (
	"context"
	"reflect"
	"testing"
)

func TestEditorArgvSplitsArguments(t *testing.T) {
	if got := editorArgv("code --wait  -n", "/tmp/f.md"); !reflect.DeepEqual(got, []string{"code", "--wait", "-n", "/tmp/f.md"}) {
		t.Fatalf("argv = %v", got)
	}
	if got := editorArgv("   ", "/tmp/f.md"); got != nil {
		t.Fatalf("argv = %v", got)
	}
	if err := runEditor(context.Background(), " ", "/tmp/x"); err == nil {
		t.Fatal("expected error for empty editor")
	}
	if err := runEditor(context.Background(), "true --ignored", "/tmp/x"); err != nil {
		t.Fatalf("editor with args failed: %v", err)
	}
}
