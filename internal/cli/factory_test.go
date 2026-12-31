package cli

import (
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/Syluxso/gears-cli/internal/api"
	"github.com/Syluxso/gears-cli/internal/fakeapi"
	"github.com/Syluxso/gears-cli/internal/verbs"
)

// GRS-141: each end of gears factory wait has its own exit code.
func TestFactoryWaitExitCodes(t *testing.T) {
	f := fakeapi.New("WS")
	srv := httptest.NewServer(f)
	defer srv.Close()
	fakeapi.Login(t, srv.URL)
	p := fakeapi.Workspace(t)
	c := verbs.Ctx{Project: p, Agent: "claude-local"}
	out, err := verbs.RunbookStart(c, verbs.RunbookStartIn{Runbook: "demo", Steps: []api.StepDef{{ID: "ok", Kind: "approval"}, {ID: "work"}}})
	if err != nil {
		t.Fatal(err)
	}
	wait := func(args ...string) int {
		t.Helper()
		factoryTimeout = 0
		return ExitCode(runIn(t, p.Root, append([]string{"-a", "claude-local", "factory", "wait", out.Run.ID}, args...)...))
	}
	if got := wait("--timeout", "200ms"); got != exitWaitTimeout {
		t.Fatalf("timeout: %d", got)
	}
	f.Advance(out.Run.ID, true)
	if got := wait(); got != 0 {
		t.Fatalf("needs me: %d", got)
	}
	f.Advance(out.Run.ID, true)
	if got := wait(); got != exitWaitFinished {
		t.Fatalf("finished: %d", got)
	}
	if got := ExitCode(errors.New("x")); got != 1 {
		t.Fatalf("other: %d", got)
	}
}
