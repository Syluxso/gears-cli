package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Syluxso/gears-cli/internal/hooks"
)

// GRS-93: gears init --stop-hook and gears hooks install / status /
// uninstall, in temp dirs only.
func TestInitStopHookAndHooksCommands(t *testing.T) {
	initEnv(t, false, "")
	ws := t.TempDir()
	settings := filepath.Join(ws, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"permissions": {"allow": ["Bash(ls)"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// GRS-143: --no-stop-hook leaves the settings as they were, and so does
	// a plain init of a workspace that is already here.
	for _, args := range [][]string{{"init", "--name", "claude-local", "--no-stop-hook", "--offline"}, {"init", "--offline"}} {
		resetInitFlags()
		if err := runIn(t, ws, args...); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(settings); string(b) != `{"permissions": {"allow": ["Bash(ls)"]}}` {
			t.Fatalf("%v touched the settings:\n%s", args, b)
		}
	}
	// A new workspace gets the hook, and what was in the settings stays.
	fresh := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fresh, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hooks.Path(fresh), []byte(`{"permissions": {"allow": ["Bash(ls)"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	resetInitFlags()
	if err := runIn(t, fresh, "init", "--name", "claude-local", "--offline"); err != nil {
		t.Fatal(err)
	}
	if st, _ := hooks.Read(fresh); !st.Installed {
		t.Fatal("a new workspace got no hook")
	}
	if b, _ := os.ReadFile(hooks.Path(fresh)); !strings.Contains(string(b), `"Bash(ls)"`) {
		t.Fatalf("settings lost:\n%s", b)
	}
	resetInitFlags()
	if err := runIn(t, ws, "init", "--stop-hook", "--offline"); err != nil {
		t.Fatal(err)
	}
	st, _ := hooks.Read(ws)
	b, _ := os.ReadFile(settings)
	if !st.Installed || st.Command != "gears runbook next --hook" || !strings.Contains(string(b), `"Bash(ls)"`) {
		t.Fatalf("init --stop-hook: %+v\n%s", st, b)
	}

	// hooks install from a subdirectory finds the root; -a bakes the label.
	sub := filepath.Join(ws, "deep")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	resetInitFlags()
	if err := runIn(t, sub, "-a", "claude-local", "hooks", "install"); err != nil {
		t.Fatal(err)
	}
	if st, _ := hooks.Read(ws); st.Command != "gears -a claude-local runbook next --hook" {
		t.Fatalf("install -a: %+v", st)
	}
	resetInitFlags()
	if err := runIn(t, sub, "hooks", "status"); err != nil {
		t.Fatal(err)
	}
	if err := runIn(t, ws, "hooks", "uninstall"); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(settings)
	if strings.Contains(string(b), hooks.Marker) || !strings.Contains(string(b), `"Bash(ls)"`) {
		t.Fatalf("uninstall:\n%s", b)
	}

	// --dir: any directory, workspace or not.
	other := t.TempDir()
	if err := runIn(t, other, "hooks", "install", "--dir", other); err != nil {
		t.Fatal(err)
	}
	if st, _ := hooks.Read(other); !st.Installed {
		t.Fatal("--dir install")
	}
	resetInitFlags()
	if err := runIn(t, t.TempDir(), "hooks", "install"); err == nil || !strings.Contains(err.Error(), "--dir") {
		t.Fatalf("outside a workspace: %v", err)
	}
}
