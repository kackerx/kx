package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadFileTool_Execute(t *testing.T) {
	baseDir := t.TempDir()
	workDir := filepath.Join(baseDir, "workspace")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Normal file inside workspace.
	if err := os.WriteFile(filepath.Join(workDir, "hello.txt"), []byte("hello agent"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Large file (> maxLen) inside workspace.
	largeContent := strings.Repeat("a", maxLen+500)
	if err := os.WriteFile(filepath.Join(workDir, "large.txt"), []byte(largeContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Secret file outside workspace + symlink escape inside workspace.
	outsideFile := filepath.Join(baseDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(workDir, "escape_link.txt")); err != nil {
		t.Fatal(err)
	}

	tool := NewReadFileTool(workDir)
	ctx := context.Background()

	t.Run("normal file", func(t *testing.T) {
		out, err := tool.Execute(ctx, json.RawMessage(`{"path":"hello.txt"}`))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out != "hello agent" {
			t.Fatalf("got %q, want %q", out, "hello agent")
		}
	})

	t.Run("truncates large file", func(t *testing.T) {
		out, err := tool.Execute(ctx, json.RawMessage(`{"path":"large.txt"}`))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.HasPrefix(out, strings.Repeat("a", maxLen)) {
			t.Fatalf("expected truncated prefix of length %d", maxLen)
		}
		if !strings.Contains(out, "截断") {
			t.Fatalf("expected truncation notice, got tail: %q", out[len(out)-30:])
		}
	})

	guardrailCases := []struct {
		name string
		args string
	}{
		{name: "parent traversal", args: `{"path":"../secret.txt"}`},
		{name: "absolute path", args: `{"path":"/etc/hosts"}`},
		{name: "symlink escape", args: `{"path":"escape_link.txt"}`},
		{name: "invalid json", args: `{invalid`},
	}

	for _, tc := range guardrailCases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tool.Execute(ctx, json.RawMessage(tc.args))
			if err == nil {
				t.Fatalf("expected guardrail error for %s, but succeeded with output: %q", tc.name, out)
			}
			if strings.Contains(out, "top-secret") {
				t.Fatalf("leaked outside file content!")
			}
		})
	}
}
