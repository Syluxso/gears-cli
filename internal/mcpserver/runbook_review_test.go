package mcpserver

import (
	"net/http/httptest"
	"testing"

	"github.com/Syluxso/gears-cli/internal/fakeapi"
)

// GRS-140: findings go back to the developer, who answers with fixed.
func TestRunbookReviewLocal(t *testing.T) {
	f := fakeapi.New("WS")
	srv := httptest.NewServer(f)
	defer srv.Close()
	fakeapi.Login(t, srv.URL)
	p := fakeapi.Workspace(t)
	dev := connectAs(t, p, "claude-local")
	rev := connectAs(t, p, "grok-cli")

	id := dev.must("runbook_start", map[string]any{"runbook": "demo", "steps": []any{
		map[string]any{"id": "review", "params": map[string]any{"maxRounds": 3, "reviewer": "other"}}, map[string]any{"id": "merge"}}})["run"].(map[string]any)["id"].(string)
	rev.must("runbook_claim", map[string]any{"run": id})
	rev.mustFail("runbook_review", map[string]any{"run": id}, "one of them")
	rev.mustFail("runbook_review", map[string]any{"run": id, "findings": "a", "fixed": "b"}, "one of them")

	rev.must("runbook_review", map[string]any{"findings": "the rule is in the handler"}) // default run: the claimed one
	next := dev.must("runbook_next", map[string]any{})                                   // the developer's again
	review := next["step"].(map[string]any)["review"].(map[string]any)
	if next["waitingOn"] != "agent" || review["phase"] != "fix" || review["findings"] != "the rule is in the handler" {
		t.Fatalf("after findings: %v", next)
	}
	out := dev.must("runbook_review", map[string]any{"fixed": "moved to the domain"})
	if out["step"].(map[string]any)["review"].(map[string]any)["phase"] != "review" {
		t.Fatalf("after fixed: %v", out)
	}
	dev.must("runbook_step_complete", map[string]any{"run": id, "evidence": []any{map[string]any{"kind": "commit", "ref": "abcdef0"}}})
	dev.mustFail("runbook_review", map[string]any{"run": id, "fixed": "x"}, "not on a review step")
}
