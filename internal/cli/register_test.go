package cli

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Syluxso/gears-cli/internal/project"
	"github.com/Syluxso/gears-cli/internal/verbs"
)

// GRS-137: a first run in a project that already lives somewhere.
func TestRegisterExistingProject(t *testing.T) {
	initEnv(t, true, "\ny\nclaude-local\n") // this directory, yes, the agent's name
	dir := filepath.Join(t.TempDir(), "My Shop")
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "remote", "add", "origin", "https://github.com/acme/shop.git"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := runIn(t, dir, "status"); err != nil {
		t.Fatal(err)
	}
	p, err := project.Find(dir)
	if err != nil {
		t.Fatal(err)
	}
	m, err := project.LoadManifest(p)
	if err != nil || len(m.Projects) != 1 {
		t.Fatalf("manifest: %+v %v", m, err)
	}
	e := m.Projects[0]
	if e.Path != "." || e.Slug != "my-shop" || !strings.Contains(e.Remote, "github.com/acme/shop") || e.ID == "" {
		t.Fatalf("entry: %+v", e)
	}
	// Commands anywhere in it carry the project's id, and a scan keeps it.
	c, err := ctxAt(filepath.Join(dir))
	if err != nil || c.Current == nil || c.Current.ID != e.ID {
		t.Fatalf("current: %+v %v", c.Current, err)
	}
	if out, err := verbs.ProjectsScan(c, verbs.ProjectsScanIn{Offline: true}); err != nil || len(out.Missing)+len(out.Added) != 0 || len(out.Projects) != 1 {
		t.Fatalf("scan: %+v %v", out, err)
	}
	if err := runIn(t, dir, "projects", "list"); err != nil {
		t.Fatal(err)
	}
}

func TestRegisterAsksAndTakesNo(t *testing.T) {
	dir := t.TempDir()
	for what, in := range map[string]string{"no": "\nn\n", "no answer": ""} {
		initEnv(t, true, in)
		if err := runIn(t, dir, "status"); !errors.Is(err, project.ErrNotBound) {
			t.Fatalf("%s: %v", what, err)
		}
	}
	initEnv(t, true, "nowhere-at-all\n")
	if err := runIn(t, dir, "status"); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Fatalf("bad path: %v", err)
	}
	if _, err := project.Find(dir); !errors.Is(err, project.ErrNotBound) {
		t.Fatalf("something was created: %v", err)
	}
	// An agent, with nobody to ask, uses init --here; no git is fine.
	initEnv(t, false, "")
	if err := runIn(t, dir, "init", "--here", "--name", "claude-local", "--offline"); err != nil {
		t.Fatal(err)
	}
	p, err := project.Find(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := project.LoadManifest(p); len(m.Projects) != 1 || m.Projects[0].Path != "." || m.Projects[0].Remote != "" {
		t.Fatalf("manifest: %+v", m)
	}
}
