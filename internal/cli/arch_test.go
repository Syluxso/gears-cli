package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Syluxso/gears-cli/internal/artifact"
	"github.com/Syluxso/gears-cli/internal/project"
	"github.com/Syluxso/gears-cli/internal/verbs"
)

// GRS-147: init writes no arch--primary.md; status shows the repo's
// archio.arch.md inside it and archio.system.md at the root; an old
// arch--primary.md is kept, not shown, and named as deprecated.
func TestArchFromArchioFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GEARS_API", "http://127.0.0.1:1")
	t.Setenv("GEARS_AGENT", "tester")
	ws := t.TempDir()
	if err := runIn(t, ws, "init", "--slug", "ws", "--prefix", "WS"); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(ws, project.Dir, "artifacts", artifact.ArchFile)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("init wrote arch--primary.md")
	}
	c, err := ctxAt(ws)
	if err != nil {
		t.Fatal(err)
	}
	m := project.Manifest{Projects: []project.ManifestEntry{{ID: "p-api", Slug: "api", Path: "projects/api"}, {ID: "p-web", Slug: "web", Path: "projects/web"}}}
	if err := m.Save(c.Project); err != nil {
		t.Fatal(err)
	}
	put := func(rel, body string) {
		t.Helper()
		f := filepath.Join(ws, rel)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("projects/web/x", "")
	put("projects/api/archio.arch.md", "# API\r\n")

	root, err := verbs.Status(c, verbs.StatusIn{})
	if err != nil {
		t.Fatal(err)
	}
	if !root.Arch.Missing || !strings.Contains(root.Arch.Hint, "archio.system.md") || root.Arch.Deprecated != "" ||
		fmt.Sprint(root.Arch.Files) != "[projects/api/archio.arch.md]" || fmt.Sprint(root.Arch.Without) != "[web]" {
		t.Fatalf("root arch: %+v", root.Arch)
	}
	put("archio.system.md", "# System\n")
	put(".gears/artifacts/"+artifact.ArchFile, "---\ntitle: Old\n---\n\nold words\n")
	if root, err = verbs.Status(c, verbs.StatusIn{}); err != nil {
		t.Fatal(err)
	}
	if root.Arch.File != "archio.system.md" || root.Arch.Body != "# System\n" || root.Arch.Deprecated != artifact.ArchFile || len(root.Artifacts.Problems) != 0 {
		t.Fatalf("root arch: %+v problems %v", root.Arch, root.Artifacts.Problems)
	}
	var b bytes.Buffer
	printStatusBrief(&b, root, 100, false)
	if !strings.Contains(b.String(), "# System") || strings.Contains(b.String(), "old words") || !strings.Contains(b.String(), "deprecated") {
		t.Fatalf("glance:\n%s", b.String())
	}
	if got, _ := os.ReadFile(old); !strings.Contains(string(got), "old words") {
		t.Fatal("the old doc was touched")
	}

	c.Current = &m.Projects[0]
	if in, err := verbs.Arch(c, verbs.ArchIn{}); err != nil || in.File != "projects/api/archio.arch.md" || in.Body != "# API\n" {
		t.Fatalf("in the repo: %+v %v", in, err)
	}
	c.Current = &m.Projects[1]
	if in, err := verbs.Arch(c, verbs.ArchIn{}); err != nil || !in.Missing || !strings.Contains(in.Hint, "web has no archio.arch.md") {
		t.Fatalf("in a repo without: %+v %v", in, err)
	}
	if _, err := verbs.ArtifactNew(c, verbs.ArtifactNewIn{Prefix: "arch", Title: "x"}); err == nil || !strings.Contains(err.Error(), "deprecated") {
		t.Fatalf("artifact new arch: %v", err)
	}
}

// The glance prints up to 60 lines of the doc and points at gears arch for
// the rest; --full prints every line.
func TestArchGlanceLimit(t *testing.T) {
	var body strings.Builder
	for i := 1; i <= 75; i++ {
		fmt.Fprintf(&body, "line %d\n", i)
	}
	out := bigStatus()
	out.Arch = verbs.ArchOut{File: "projects/api/archio.arch.md", Body: body.String()}
	var b bytes.Buffer
	printStatusBrief(&b, out, 80, false)
	got := b.String()
	if !strings.Contains(got, "line 60\n") || strings.Contains(got, "line 61\n") || !strings.Contains(got, "… gears arch for the rest (15 more lines)") {
		t.Fatalf("glance limit wrong:\n%s", got[strings.Index(got, "arch "):])
	}

	short := bigStatus()
	short.Arch = verbs.ArchOut{File: "projects/api/archio.arch.md", Body: "a\nb\n"}
	b.Reset()
	printStatusBrief(&b, short, 80, false)
	if !strings.HasSuffix(b.String(), "arch      "+"projects/api/archio.arch.md"+"\na\nb\n") || strings.Contains(b.String(), "for the rest") {
		t.Fatalf("short doc not shown whole:\n%s", b.String())
	}

	b.Reset()
	printArch(&b, out.Arch, 0, style{})
	if !strings.Contains(b.String(), "line 75\n") || strings.Contains(b.String(), "for the rest") {
		t.Fatal("full print cut the doc")
	}
}
