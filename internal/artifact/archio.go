package artifact

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Syluxso/gears-cli/internal/project"
	"github.com/Syluxso/gears-cli/internal/store"
)

// Archio files (GRS-147): archio.*.md live in the repos, and what no single
// repo owns in archio.system.md at the workspace root. The file there is the
// authority. Each is copied into the record as {project}--archio.*.md so
// every platform can read it; the copy is never edited, and never deleted
// because a checkout lacks the file (it may only be another branch).
const (
	ArchioPrefix = "archio"
	ArchioArch   = "arch"
	ArchioSystem = "system"
)

var archioFile = regexp.MustCompile(`^archio\.([a-z0-9][a-z0-9._-]*)\.md$`)

// ArchioName is the record's name for a project's archio file.
func ArchioName(projectSlug, slug string) string {
	return projectSlug + sep + ArchioPrefix + "." + slug + ".md"
}

// ArchioSource is one archio file where it is kept.
type ArchioSource struct {
	ProjectID string // empty for archio.system.md, which is the workspace's
	Project   string // project slug; the workspace's for archio.system.md
	Slug      string // arch, audit, glossary, system ...
	Path      string // absolute
	Rel       string // relative to the workspace root, forward slashes
}

// ArchioSources finds the archio files on this disk: archio.system.md first,
// then each project's, in manifest order.
func ArchioSources(p *project.Project) ([]ArchioSource, error) {
	var out []ArchioSource
	add := func(id, slug, rel string, want func(string) bool) {
		dir := filepath.Join(p.Root, filepath.FromSlash(rel))
		entries, _ := os.ReadDir(dir) // a repo that is not here has none
		for _, e := range entries {
			m := archioFile.FindStringSubmatch(e.Name())
			if e.IsDir() || m == nil || !want(m[1]) {
				continue
			}
			r := e.Name()
			if rel != project.RootPath {
				r = rel + "/" + r
			}
			out = append(out, ArchioSource{ProjectID: id, Project: slug, Slug: m[1], Path: filepath.Join(dir, e.Name()), Rel: r})
		}
	}
	if !p.IsWorkspace() {
		add(p.ID, p.Slug, project.RootPath, func(string) bool { return true })
		return out, nil
	}
	add("", p.Slug, project.RootPath, func(s string) bool { return s == ArchioSystem })
	m, err := project.LoadManifest(p)
	if err != nil {
		return nil, err
	}
	for _, e := range m.Projects {
		if !e.Missing {
			add(e.ID, e.Slug, e.Path, func(s string) bool { return e.Path != project.RootPath || s != ArchioSystem })
		}
	}
	return out, nil
}

// importArchio brings the record's copies in step with the repos. Only a
// file that changed here since this machine last looked is copied, so an old
// checkout never takes the record back to what it holds.
func importArchio(p *project.Project) ([]Change, error) {
	sources, err := ArchioSources(p)
	if err != nil || len(sources) == 0 {
		return nil, err
	}
	db, err := store.Open(p)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var changes []Change
	for _, s := range sources {
		data, err := os.ReadFile(s.Path)
		if err != nil {
			return nil, err
		}
		if len(data) == 0 {
			continue // nothing written yet, and the API takes no empty body
		}
		h, key, now := hash(string(data)), "archio:"+s.Project+":"+s.Slug, store.Now()
		var seen string
		if err := db.QueryRow(`SELECT value FROM sync_state WHERE key = ?`, key).Scan(&seen); err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		var id, file, have string
		err = db.QueryRow(`SELECT id, file, body_hash FROM artifacts WHERE prefix = ? AND project_id = ? AND lower(slug) = ?`,
			ArchioPrefix, s.ProjectID, s.Slug).Scan(&id, &file, &have)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		isNew := err == sql.ErrNoRows
		action, detail := "", "from "+s.Rel
		switch {
		case isNew && seen == h:
			continue // its copy was deleted on request; a change brings it back
		case isNew:
			id, file, action = project.NewID(), ArchioName(s.Project, s.Slug), "adopted"
		case have == h:
			// In step. An older gears knew no shape for it and said so: clear
			// that. Put the copy back if it is gone.
			if _, err := db.Exec(`UPDATE artifacts SET shape_ok = 1, shape_errors = '' WHERE id = ? AND shape_ok = 0`, id); err != nil {
				return nil, err
			}
			if _, err := os.Stat(filepath.Join(p.ArtifactsDir(), file)); err == nil {
				if err := setSeen(db, key, seen, h); err != nil {
					return nil, err
				}
				continue
			}
		case seen == h:
			continue // unchanged here; the record holds a newer one
		case seen == "":
			// First look on this machine, and the record says otherwise:
			// there is no telling which is newer, so the record stands.
			changes = append(changes, Change{"kept", file, "differs from " + s.Rel + "; that file goes up when it next changes"})
			if err := setSeen(db, key, seen, h); err != nil {
				return nil, err
			}
			continue
		default:
			action = "updated"
		}
		if err := os.MkdirAll(p.ArtifactsDir(), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(p.ArtifactsDir(), file), data, 0o644); err != nil {
			return nil, err
		}
		// The title is the name people know it by, project included, so
		// every list shows whose it is.
		switch {
		case isNew:
			_, err = db.Exec(`INSERT INTO artifacts
				(id, prefix, slug, file, title, status, created_at, created_by, updated_at, body_hash, file_present, shape_ok, shape_errors, project_id)
				VALUES (?, ?, ?, ?, ?, '', ?, 'archio', ?, ?, 1, 1, '', ?)`, id, ArchioPrefix, s.Slug, file, ArchioName(s.Project, s.Slug), now, now, h, s.ProjectID)
		case action == "updated":
			_, err = db.Exec(`UPDATE artifacts SET title = ?, body_hash = ?, file_present = 1, shape_ok = 1, shape_errors = '', updated_at = ? WHERE id = ?`,
				ArchioName(s.Project, s.Slug), h, now, id)
		default:
			_, err = db.Exec(`UPDATE artifacts SET file_present = 1 WHERE id = ?`, id)
		}
		if err != nil {
			return nil, err
		}
		if err := setSeen(db, key, seen, h); err != nil {
			return nil, err
		}
		if action != "" {
			changes = append(changes, Change{action, file, detail})
		}
	}
	return changes, nil
}

func setSeen(db *sql.DB, key, was, h string) error {
	if was == h {
		return nil
	}
	_, err := db.Exec(`INSERT INTO sync_state (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, h)
	return err
}

// parseArchio reads {project}--archio.<slug>.md.
func parseArchio(file string) (slug string, ok bool) {
	i := strings.Index(file, sep+ArchioPrefix+".")
	if i <= 0 {
		return "", false
	}
	m := archioFile.FindStringSubmatch(file[i+len(sep):])
	if m == nil {
		return "", false
	}
	return m[1], true
}
