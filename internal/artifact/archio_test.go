package artifact

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Syluxso/gears-cli/internal/project"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func files(t *testing.T, p *project.Project) map[string]Artifact {
	t.Helper()
	l, err := List(p)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Artifact{}
	for _, a := range l {
		out[a.File] = a
	}
	return out
}

// GRS-147: archio files are copied into the record per project; the repo's
// file wins, and a copy is never lost or made up.
func TestArchioFilesFollowTheRepos(t *testing.T) {
	root := t.TempDir()
	res, err := project.Init(root, "shop", "SH")
	if err != nil {
		t.Fatal(err)
	}
	p := res.Project
	m := project.Manifest{Projects: []project.ManifestEntry{{ID: "p-api", Slug: "api", Path: "projects/api"}, {ID: "p-web", Slug: "web", Path: "projects/web"}}}
	if err := m.Save(p); err != nil {
		t.Fatal(err)
	}
	api, web := filepath.Join(root, "projects/api"), filepath.Join(root, "projects/web")
	write(t, filepath.Join(api, "archio.arch.md"), "# API\n")
	write(t, filepath.Join(api, "archio.audit.md"), "# Audit\n")
	write(t, filepath.Join(api, "README.md"), "no")
	write(t, filepath.Join(web, "archio.arch.md"), "# Web\n")
	write(t, filepath.Join(root, "archio.system.md"), "# System\n")
	write(t, filepath.Join(root, "archio.arch.md"), "# Not a project's\n")

	got := files(t, p)
	want := map[string]string{"api--archio.arch.md": "p-api", "api--archio.audit.md": "p-api", "web--archio.arch.md": "p-web", "shop--archio.system.md": ""}
	if len(got) != len(want) {
		t.Fatalf("artifacts %v", got)
	}
	for f, pid := range want {
		a, ok := got[f]
		if !ok || a.ProjectID != pid || a.Title != f || a.Prefix != "archio" || !a.ShapeOK {
			t.Fatalf("%s: %+v", f, a)
		}
	}
	arch := got["api--archio.arch.md"]

	// The repo changes: the copy follows, same row. The copy changes: ignored.
	write(t, filepath.Join(api, "archio.arch.md"), "# API 2\n")
	a := files(t, p)[arch.File]
	if a.ID != arch.ID || read(t, a.Path) != "# API 2\n" || a.BodyHash != Hash("# API 2\n") {
		t.Fatalf("after an edit: %+v", a)
	}
	write(t, a.Path, "# edited copy\n")
	if b := files(t, p)[arch.File]; b.BodyHash != a.BodyHash {
		t.Fatal("an edited copy changed the row")
	}

	// Another branch without the file: the copy stays.
	os.Remove(filepath.Join(web, "archio.arch.md"))
	if w := files(t, p)["web--archio.arch.md"]; !w.FilePresent || read(t, w.Path) != "# Web\n" {
		t.Fatalf("copy lost with the checkout: %+v", w)
	}

	// Deleted on request: stays deleted until the repo's file changes.
	if _, err := Delete(p, "api--archio.audit.md"); err != nil {
		t.Fatal(err)
	}
	if _, back := files(t, p)["api--archio.audit.md"]; back {
		t.Fatal("a deleted copy came straight back")
	}
	if read(t, filepath.Join(api, "archio.audit.md")) != "# Audit\n" {
		t.Fatal("the repo's own file was touched")
	}
	write(t, filepath.Join(api, "archio.audit.md"), "# Audit 2\n")
	if _, back := files(t, p)["api--archio.audit.md"]; !back {
		t.Fatal("a changed file was not copied")
	}
	if _, err := New(p, "archio", "arch", "t"); err == nil {
		t.Fatal("artifact new archio: want a refusal")
	}
}

func TestParseArchio(t *testing.T) {
	for f, slug := range map[string]string{"gears-api--archio.arch.md": "arch", "a--b--archio.tests.example.md": "tests.example"} {
		if pre, s, ok := Parse(f); !ok || pre != "archio" || s != slug {
			t.Errorf("%s: %s %s %v", f, pre, s, ok)
		}
	}
	for _, f := range []string{"archio--arch.md", "archio.arch.md", "x--archio.md", "x--archio.arch.md.conflict"} {
		if _, _, ok := Parse(f); ok {
			t.Errorf("%s parsed", f)
		}
	}
}
