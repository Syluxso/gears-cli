package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Syluxso/gears-cli/internal/project"
	"github.com/Syluxso/gears-cli/internal/verbs"
)

// GRS-147: the arch and status tools carry the same archio file, and
// artifact_new no longer makes an arch artifact.
func TestArchOverMCP(t *testing.T) {
	dir := t.TempDir()
	res, err := project.Init(dir, "archtest", "AR")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(verbs.Ctx{Project: res.Project, Agent: "tester"}, "test")
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	call := func(name string, args map[string]any) (*mcp.CallToolResult, map[string]any) {
		r, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var out map[string]any
		if len(r.Content) > 0 {
			if tc, ok := r.Content[0].(*mcp.TextContent); ok {
				_ = json.Unmarshal([]byte(tc.Text), &out)
			}
		}
		return r, out
	}

	_, a := call("arch", map[string]any{})
	if a["missing"] != true || a["hint"] == "" {
		t.Fatalf("arch before init: %v", a)
	}
	if r, _ := call("artifact_new", map[string]any{"prefix": "arch", "title": "Whatever"}); !r.IsError {
		t.Fatal("artifact_new arch: want a tool error")
	}
	if err := os.WriteFile(filepath.Join(dir, "archio.system.md"), []byte("# System\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, a = call("arch", map[string]any{})
	if a["file"] != "archio.system.md" || a["body"] != "# System\n" || a["missing"] != nil {
		t.Fatalf("arch: %v", a)
	}
	_, s := call("status", map[string]any{})
	if arch, _ := s["arch"].(map[string]any); arch["file"] != a["file"] || arch["body"] != a["body"] {
		t.Fatalf("status arch: %v", arch)
	}
}
