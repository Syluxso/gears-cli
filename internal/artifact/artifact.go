// Package artifact manages the prefixed files in .gears/artifacts/ and the
// rows that rule them. Row first, file second: New inserts the record, then
// writes the file. The file is the data (body, and the title/status an agent
// may edit in front matter); the row is the rule (identity, tags, hash,
// shape result). Reconcile keeps the two honest.
package artifact

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Syluxso/gears-cli/internal/project"
	"github.com/Syluxso/gears-cli/internal/session"
	"github.com/Syluxso/gears-cli/internal/shape"
	"github.com/Syluxso/gears-cli/internal/store"
)

// Prefixes in display order. "shape" files live beside these but are schemas,
// not artifacts, so they are not listed.
// archio copies come from the repos (archio.go) and arch is deprecated
// (GRS-147): neither is made with artifact new.
var Prefixes = []string{"archio", "arch", "adr", "story", "idea", "index", "ticket-dev", "free", "runbook"}

// ArchFile was the workspace's one architecture artifact (GRS-41). It is
// deprecated (GRS-147): archio files replace it. Nothing writes or shows it
// any more; one that exists is kept, and synced, until a person deletes it.
const ArchFile = "arch--primary.md"

// archSlug is the only slug an arch artifact takes.
const archSlug = "primary"

// ArchStub is the body gears init used to write. Sync still knows it, to tell
// an untouched stub from a doc someone wrote.
func ArchStub(title string) string {
	if strings.TrimSpace(title) == "" {
		title = "Architecture"
	}
	fm := title
	if strings.ContainsAny(fm, ":#'\"\n") {
		fm = fmt.Sprintf("%q", fm)
	}
	return "---\ntitle: " + fm + "\n---\n\n# " + title + "\n\n" +
		"The master design doc for this workspace: gears status always shows it in full. Edit it with gears arch edit.\n\n" +
		"## Context\n\n\n## Boundaries\n\n\n## Current Shape\n\n\n## Open Questions\n\n"
}

// Ext is the file extension per prefix. Runbooks are YAML definitions; the
// rest are markdown with front matter.
func Ext(prefix string) string {
	if prefix == "runbook" {
		return ".yaml"
	}
	return ".md"
}

// Artifact is a row joined with what is on disk.
type Artifact struct {
	ID          string
	Prefix      string
	Slug        string
	File        string // base name
	Path        string // absolute
	Title       string
	Status      string
	CreatedAt   time.Time
	CreatedBy   string
	UpdatedAt   time.Time
	BodyHash    string
	FilePresent bool
	ShapeOK     bool
	ShapeErrors []string
	Tags        []string
	// ProjectID is the project the artifact belongs to, empty for a
	// workspace-level one. A tag on the row, not a place: every artifact of
	// the workspace lives flat in the root's .gears/artifacts/ (GRS-40).
	ProjectID string
}

const sep = "--"

func isPrefix(p string) bool {
	for _, q := range Prefixes {
		if q == p {
			return true
		}
	}
	return false
}

// Parse splits "<prefix>--<slug>.<ext>" into its parts; ok is false for
// files that are not artifacts (shapes, conflicts, stray files).
func Parse(file string) (prefix, slug string, ok bool) {
	if slug, ok := parseArchio(file); ok {
		return ArchioPrefix, slug, true
	}
	i := strings.Index(file, sep)
	if i <= 0 {
		return "", "", false
	}
	prefix = file[:i]
	if !isPrefix(prefix) || prefix == ArchioPrefix {
		return "", "", false
	}
	rest := file[i+len(sep):]
	if !strings.HasSuffix(rest, Ext(prefix)) {
		return "", "", false
	}
	slug = strings.TrimSuffix(rest, Ext(prefix))
	if slug == "" {
		return "", "", false
	}
	return prefix, slug, true
}

// New creates a workspace-level artifact (or, in a standalone project
// binding, one of that project's). See NewFor.
func New(p *project.Project, prefix, title, agent string) (*Artifact, error) {
	return NewFor(p, "", prefix, title, agent)
}

// NewFor creates the row, then the file seeded from the prefix's shape,
// tagged with projectID (empty: the binding's default, see DefaultProject).
// ADRs are numbered (adr--001-...) so their order is visible in a listing.
// File names are unique across the workspace: a name already taken, by any
// project, is refused.
func NewFor(p *project.Project, projectID, prefix, title, agent string) (*Artifact, error) {
	if projectID == "" {
		projectID = DefaultProject(p)
	}
	if !isPrefix(prefix) {
		return nil, fmt.Errorf("unknown prefix %q; one of %s", prefix, strings.Join(Prefixes, ", "))
	}
	if prefix == ArchioPrefix {
		return nil, fmt.Errorf("archio files are written in their repo (gears archio init, gears archio draft) and copied here by themselves")
	}
	if prefix == "runbook" {
		return nil, fmt.Errorf("runbooks are authored with: gears runbook new %q", title)
	}
	if prefix == "arch" {
		// One per workspace, always arch--primary.md, always workspace-level.
		if err := archTaken(p); err != nil {
			return nil, err
		}
		if strings.TrimSpace(title) == "" {
			title = "Architecture"
		}
		projectID = DefaultProject(p)
	}
	slug := project.Slugify(title)
	if prefix == "arch" {
		slug = archSlug
	}
	if slug == "" {
		return nil, fmt.Errorf("title %q produces an empty slug", title)
	}
	if prefix == "adr" {
		n, err := nextADRNumber(p)
		if err != nil {
			return nil, err
		}
		slug = fmt.Sprintf("%03d-%s", n, slug)
	}
	if agent == "" {
		agent = session.DefaultAgent()
	}

	set, err := shape.Load(p.ArtifactsDir())
	if err != nil {
		return nil, err
	}
	s, ok := set[prefix]
	if !ok {
		return nil, fmt.Errorf("no shape for prefix %q", prefix)
	}

	if err := os.MkdirAll(p.ArtifactsDir(), 0o755); err != nil {
		return nil, err
	}
	file := prefix + sep + slug + Ext(prefix)
	path := filepath.Join(p.ArtifactsDir(), file)
	if _, err := os.Stat(path); err == nil {
		return nil, fmt.Errorf("%s already exists in this workspace; artifact file names are unique across its projects, pick another title", file)
	}

	front := map[string]string{
		"title":  title,
		"date":   time.Now().Format("2006-01-02"),
		"status": "draft",
	}
	wanted := map[string]string{}
	for _, k := range s.FrontMatter {
		wanted[k] = front[k]
	}
	body := s.Seed(wanted)
	if prefix == "arch" {
		body = ArchStub(title)
	}
	status := ""
	if containsKey(s.FrontMatter, "status") {
		status = "draft"
	}

	db, err := store.Open(p)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	// Row first. The id is minted here so the artifact exists before any
	// server has seen it.
	a := &Artifact{
		ID: project.NewID(), Prefix: prefix, Slug: slug, File: file, Path: path,
		Title: title, Status: status, CreatedBy: agent,
		BodyHash: hash(body), FilePresent: true, ProjectID: projectID,
	}
	now := store.Now()
	errs := s.Validate(mustSplit(body))
	a.ShapeOK = len(errs) == 0
	a.ShapeErrors = errs
	if _, err := db.Exec(`INSERT INTO artifacts
		(id, prefix, slug, file, title, status, created_at, created_by, updated_at, body_hash, file_present, shape_ok, shape_errors, project_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?)`,
		a.ID, a.Prefix, a.Slug, a.File, a.Title, a.Status, now, a.CreatedBy, now, a.BodyHash, b2i(a.ShapeOK), strings.Join(errs, "; "), a.ProjectID,
	); err != nil {
		return nil, err
	}
	a.CreatedAt, a.UpdatedAt = store.Parse(now), store.Parse(now)

	// File second.
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		_, _ = db.Exec(`UPDATE artifacts SET file_present = 0 WHERE id = ?`, a.ID)
		return nil, err
	}
	return a, nil
}

// List returns every artifact row, with tags, in prefix order then name.
// It reconciles first so the listing reflects the disk.
func List(p *project.Project) ([]Artifact, error) {
	if _, err := Reconcile(p); err != nil {
		return nil, err
	}
	if !store.Exists(p) {
		return nil, nil
	}
	db, err := store.Open(p)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return list(db, p)
}

func list(db *sql.DB, p *project.Project) ([]Artifact, error) {
	rows, err := db.Query(`SELECT id, prefix, slug, file, title, status, created_at, created_by, updated_at, body_hash, file_present, shape_ok, shape_errors, project_id FROM artifacts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Artifact
	for rows.Next() {
		var a Artifact
		var created, updated, serrs string
		var present, ok int
		if err := rows.Scan(&a.ID, &a.Prefix, &a.Slug, &a.File, &a.Title, &a.Status, &created, &a.CreatedBy, &updated, &a.BodyHash, &present, &ok, &serrs, &a.ProjectID); err != nil {
			return nil, err
		}
		a.CreatedAt, a.UpdatedAt = store.Parse(created), store.Parse(updated)
		a.FilePresent, a.ShapeOK = present == 1, ok == 1
		if serrs != "" {
			a.ShapeErrors = strings.Split(serrs, "; ")
		}
		a.Path = filepath.Join(p.ArtifactsDir(), a.File)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	tags, err := db.Query(`SELECT artifact_id, tag FROM artifact_tags ORDER BY tag`)
	if err != nil {
		return nil, err
	}
	defer tags.Close()
	byID := map[string][]string{}
	for tags.Next() {
		var id, tag string
		if err := tags.Scan(&id, &tag); err != nil {
			return nil, err
		}
		byID[id] = append(byID[id], tag)
	}
	for i := range out {
		out[i].Tags = byID[out[i].ID]
	}
	rank := map[string]int{}
	for i, pre := range Prefixes {
		rank[pre] = i
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Prefix != out[j].Prefix {
			return rank[out[i].Prefix] < rank[out[j].Prefix]
		}
		return out[i].File < out[j].File
	})
	return out, nil
}

// Find returns one artifact by file name, id, id prefix, or the id's tail
// (the short id listings show).
func Find(p *project.Project, key string) (*Artifact, error) {
	all, err := List(p)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].File == key || all[i].ID == key || strings.HasPrefix(all[i].ID, key) || (len(key) >= 6 && strings.HasSuffix(all[i].ID, key)) {
			return &all[i], nil
		}
	}
	return nil, fmt.Errorf("no artifact %q", key)
}

// Tag adds (+name) and removes (-name) tags on an artifact. Bare names add.
func Tag(p *project.Project, key string, changes []string) (*Artifact, error) {
	a, err := Find(p, key)
	if err != nil {
		return nil, err
	}
	db, err := store.Open(p)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	for _, c := range changes {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		switch {
		case strings.HasPrefix(c, "-"):
			if _, err := db.Exec(`DELETE FROM artifact_tags WHERE artifact_id = ? AND tag = ?`, a.ID, project.Slugify(c[1:])); err != nil {
				return nil, err
			}
		default:
			tag := project.Slugify(strings.TrimPrefix(c, "+"))
			if tag == "" {
				continue
			}
			if _, err := db.Exec(`INSERT OR IGNORE INTO artifact_tags (artifact_id, tag) VALUES (?, ?)`, a.ID, tag); err != nil {
				return nil, err
			}
		}
	}
	_, _ = db.Exec(`UPDATE artifacts SET updated_at = ? WHERE id = ?`, store.Now(), a.ID)
	return Find(p, a.File)
}

// Delete removes an artifact's row and its file in one step, so Reconcile
// neither regenerates the file nor re-adopts it, and leaves a tombstone the
// next sync pushes as a delete. key is a file name (or a path to one), an id,
// or 6+ leading or trailing digits of one. Ids are UUID v7, so the leading
// digits are a timestamp shared by artifacts made together; a key that
// matches more than one artifact is refused rather than picking one.
func Delete(p *project.Project, key string) (*Artifact, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, fmt.Errorf("which artifact? give a file name or id")
	}
	all, err := List(p)
	if err != nil {
		return nil, err
	}
	base := filepath.Base(key)
	id := strings.ToLower(strings.TrimPrefix(key, "#"))
	var hits []Artifact
	for _, a := range all {
		if a.File == base || a.ID == id {
			hits = []Artifact{a}
			break
		}
		if len(id) >= 6 && (strings.HasPrefix(a.ID, id) || strings.HasSuffix(a.ID, id)) {
			hits = append(hits, a)
		}
	}
	switch len(hits) {
	case 0:
		return nil, fmt.Errorf("no artifact %q", key)
	case 1:
	default:
		return nil, fmt.Errorf("%q matches %d artifacts; give more of the id or the file name", key, len(hits))
	}
	a := hits[0]
	db, err := store.Open(p)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if err := drop(db, p, a.ID, true); err != nil {
		return nil, err
	}
	a.FilePresent = false
	return &a, nil
}

// Forget removes the row and the file for a delete pulled from the server.
// No tombstone: the server already has the delete.
func Forget(db *sql.DB, p *project.Project, id string) error {
	return drop(db, p, id, false)
}

// drop deletes the row (tags cascade) and the file in one transaction: the
// row goes only if the file goes too, so neither half is left for Reconcile
// to rebuild the other from.
func drop(db *sql.DB, p *project.Project, id string, tombstone bool) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var file string
	err = tx.QueryRow(`SELECT file FROM artifacts WHERE id = ?`, id).Scan(&file)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM artifact_tags WHERE artifact_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM artifacts WHERE id = ?`, id); err != nil {
		return err
	}
	if tombstone {
		if _, err := tx.Exec(`INSERT INTO sync_deletes (tbl, id, deleted_at) VALUES ('artifacts', ?, ?)
			ON CONFLICT(tbl, id) DO UPDATE SET deleted_at = excluded.deleted_at`, id, store.Now()); err != nil {
			return err
		}
	}
	if err := os.Remove(filepath.Join(p.ArtifactsDir(), file)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return tx.Commit()
}

// Change is one thing Reconcile did, for the CLI to print.
type Change struct {
	Action string // regenerated | adopted | updated | missing
	File   string
	Detail string
}

// Reconcile walks rows and files and makes them agree:
//   - row, no file: regenerate the file from the shape seed and row metadata
//   - file, no row: adopt it (new row), validate, flag
//   - both, hash differs: file wins; update title/status/hash/shape result
//   - archio copies follow the file in the repo instead (importArchio)
//
// It is safe to run at any time and is run by list and status.
func Reconcile(p *project.Project) ([]Change, error) {
	changes, err := importArchio(p)
	if err != nil {
		return nil, err
	}
	entries, _ := os.ReadDir(p.ArtifactsDir())
	onDisk := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if _, _, ok := Parse(e.Name()); ok {
			onDisk[e.Name()] = true
		}
	}
	if len(onDisk) == 0 && !store.Exists(p) {
		return nil, nil
	}

	db, err := store.Open(p)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := list(db, p)
	if err != nil {
		return nil, err
	}
	set, err := shape.Load(p.ArtifactsDir())
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	for _, a := range rows {
		seen[a.File] = true
		if a.Prefix == ArchioPrefix || (a.Prefix == "arch" && !onDisk[a.File]) {
			// An archio copy is not edited here, and neither it nor the
			// deprecated arch doc is ever made up from a seed.
			if a.FilePresent != onDisk[a.File] {
				_, _ = db.Exec(`UPDATE artifacts SET file_present = ? WHERE id = ?`, b2i(onDisk[a.File]), a.ID)
			}
			continue
		}
		if !onDisk[a.File] {
			// Regenerate from the shape seed and what the row knows.
			s := set[a.Prefix]
			body := ""
			if s != nil && a.Prefix != "runbook" {
				front := map[string]string{"title": a.Title, "status": a.Status, "date": a.CreatedAt.Format("2006-01-02")}
				wanted := map[string]string{}
				for _, k := range s.FrontMatter {
					wanted[k] = front[k]
				}
				body = s.Seed(wanted)
			}
			if err := os.MkdirAll(p.ArtifactsDir(), 0o755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(a.Path, []byte(body), 0o644); err != nil {
				return nil, err
			}
			// A cache fill, not an edit: updated_at stays, so sync does not
			// push the seed over the real body (a row pulled without its
			// content, e.g. no file store, would otherwise be clobbered).
			errs := validate(set, a.Prefix, body)
			_, _ = db.Exec(`UPDATE artifacts SET file_present = 1, body_hash = ?, shape_ok = ?, shape_errors = ? WHERE id = ?`,
				hash(body), b2i(len(errs) == 0), strings.Join(errs, "; "), a.ID)
			changes = append(changes, Change{"regenerated", a.File, "from row (file was missing)"})
			continue
		}
		data, err := os.ReadFile(a.Path)
		if err != nil {
			return nil, err
		}
		body := string(data)
		h := hash(body)
		if h == a.BodyHash && a.FilePresent {
			continue
		}
		// File wins for body, title, status.
		title, status := a.Title, a.Status
		if a.Prefix != "runbook" {
			if doc, err := shape.Split(body); err == nil {
				if t, ok := doc.FrontMatter["title"].(string); ok && strings.TrimSpace(t) != "" {
					title = t
				}
				if st, ok := doc.FrontMatter["status"].(string); ok {
					status = st
				}
			}
		}
		errs := validate(set, a.Prefix, body)
		_, _ = db.Exec(`UPDATE artifacts SET file_present = 1, body_hash = ?, title = ?, status = ?, shape_ok = ?, shape_errors = ?, updated_at = ? WHERE id = ?`,
			h, title, status, b2i(len(errs) == 0), strings.Join(errs, "; "), store.Now(), a.ID)
		changes = append(changes, Change{"updated", a.File, "file changed; row follows"})
	}

	// Files with no row: adopt.
	for file := range onDisk {
		if seen[file] {
			continue
		}
		prefix, slug, _ := Parse(file)
		if prefix == ArchioPrefix {
			continue // a stray copy: only a repo's file makes a row
		}
		path := filepath.Join(p.ArtifactsDir(), file)
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		body := string(data)
		title, status := slug, ""
		if prefix != "runbook" {
			if doc, err := shape.Split(body); err == nil {
				if t, ok := doc.FrontMatter["title"].(string); ok && strings.TrimSpace(t) != "" {
					title = t
				}
				if st, ok := doc.FrontMatter["status"].(string); ok {
					status = st
				}
			}
		}
		errs := validate(set, prefix, body)
		now := store.Now()
		if _, err := db.Exec(`INSERT INTO artifacts
			(id, prefix, slug, file, title, status, created_at, created_by, updated_at, body_hash, file_present, shape_ok, shape_errors, project_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?)`,
			project.NewID(), prefix, slug, file, title, status, now, "adopted", now, hash(body), b2i(len(errs) == 0), strings.Join(errs, "; "), DefaultProject(p),
		); err != nil {
			return nil, err
		}
		changes = append(changes, Change{"adopted", file, "file had no row"})
	}
	return changes, nil
}

// Validate re-reads one artifact and checks it against its shape. Runbooks
// are validated by the runbook package; here they only need to exist.
func Validate(p *project.Project, a Artifact) []string {
	set, err := shape.Load(p.ArtifactsDir())
	if err != nil {
		return []string{err.Error()}
	}
	data, err := os.ReadFile(a.Path)
	if err != nil {
		return []string{"file missing: " + a.File}
	}
	return validate(set, a.Prefix, string(data))
}

func validate(set shape.Set, prefix, body string) []string {
	if prefix == ArchioPrefix {
		return nil // gears archio health checks these, in the repo
	}
	if prefix == "runbook" {
		if strings.TrimSpace(body) == "" {
			return []string{"empty runbook"}
		}
		return nil
	}
	s, ok := set[prefix]
	if !ok {
		return []string{"no shape for prefix " + prefix}
	}
	doc, err := shape.Split(body)
	if err != nil {
		return []string{err.Error()}
	}
	return s.Validate(doc)
}

// archTaken refuses a second arch artifact: there is one per workspace.
func archTaken(p *project.Project) error {
	list, err := List(p)
	if err != nil {
		return err
	}
	for _, a := range list {
		if a.Prefix == "arch" {
			return fmt.Errorf("this workspace already has its architecture artifact (%s); there is one per workspace: edit it with gears arch edit", a.File)
		}
	}
	if _, err := os.Stat(filepath.Join(p.ArtifactsDir(), ArchFile)); err == nil {
		return fmt.Errorf("%s already exists; there is one per workspace: edit it with gears arch edit", ArchFile)
	}
	return nil
}

func nextADRNumber(p *project.Project) (int, error) {
	list, err := List(p)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, a := range list {
		if a.Prefix != "adr" {
			continue
		}
		var k int
		if _, err := fmt.Sscanf(a.Slug, "%03d-", &k); err == nil && k > n {
			n = k
		}
	}
	return n + 1, nil
}

// DefaultProject is the project an artifact made or adopted without one
// belongs to: none at a workspace root, the binding itself in a standalone
// project binding (a clone bound by remote, with no workspace above it).
func DefaultProject(p *project.Project) string {
	if p.IsWorkspace() {
		return ""
	}
	return p.ID
}

// Hash is the body hash sync compares: sha256 of the LF-normalised body, 16 hex chars.
func Hash(s string) string { return hash(s) }

func hash(s string) string {
	sum := sha256.Sum256([]byte(strings.ReplaceAll(s, "\r\n", "\n")))
	return hex.EncodeToString(sum[:8])
}

func mustSplit(body string) shape.Document {
	doc, _ := shape.Split(body)
	return doc
}

func containsKey(keys []string, k string) bool {
	for _, x := range keys {
		if x == k {
			return true
		}
	}
	return false
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
