package verbs

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Syluxso/gears-cli/internal/api"
	"github.com/Syluxso/gears-cli/internal/fakeapi"
)

// GRS-141: gears factory wait.

type waited struct {
	out *api.RunNext
	err error
}

func waitEnv(t *testing.T) (*fakeapi.Server, Ctx, Ctx) {
	t.Helper()
	f := fakeapi.New("WS")
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	fakeapi.Login(t, srv.URL)
	p := fakeapi.Workspace(t)
	return f, Ctx{Project: p, Agent: "claude-local"}, Ctx{Project: p, Agent: "grok-cli"}
}

func waitFor(t *testing.T, c Ctx, in RunbookWaitIn) <-chan waited {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := make(chan waited, 1)
	go func() {
		out, err := RunbookWait(ctx, c, in)
		ch <- waited{out, err}
	}()
	return ch
}

func within(t *testing.T, ch <-chan waited, d time.Duration) waited {
	t.Helper()
	select {
	case w := <-ch:
		return w
	case <-time.After(d):
		t.Fatal("still waiting")
	}
	return waited{}
}

func stillWaiting(t *testing.T, ch <-chan waited) {
	t.Helper()
	select {
	case w := <-ch:
		t.Fatalf("came back early: %+v %v", w.out, w.err)
	case <-time.After(300 * time.Millisecond):
	}
}

// streamUp waits until n streams are open.
func streamUp(t *testing.T, f *fakeapi.Server, n int) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if f.Subscribers() >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no live stream")
}

// slow keeps the checks out of the way, so only an event can wake it.
func slow(run string) RunbookWaitIn {
	return RunbookWaitIn{Run: run, Poll: time.Hour, LivePoll: time.Hour, Settle: time.Millisecond}
}

func TestWaitWakesOnLiveEvent(t *testing.T) {
	f, me, other := waitEnv(t)
	id := hookStart(t, me, "demo", api.StepDef{ID: "ok", Kind: "approval"}, api.StepDef{ID: "move", Kind: "card.move"}, api.StepDef{ID: "work"})
	mine, theirs := waitFor(t, me, slow(id)), waitFor(t, other, slow(id))
	streamUp(t, f, 2)
	stillWaiting(t, mine)
	f.Advance(id, false) // the person approves: now the system's step
	stillWaiting(t, mine)
	f.Advance(id, false) // the system is done: now the agent's
	w := within(t, mine, 5*time.Second)
	if w.err != nil || w.out.Step.ID != "work" || w.out.WaitingOn != "agent" || !strings.Contains(NextText(w.out), "needs you: work. work. Then runbook_step_complete") {
		t.Fatalf("woke with %+v %v", w.out, w.err)
	}
	// Someone who does not own the run is not woken by the owner's step,
	// and hears when it is over.
	stillWaiting(t, theirs)
	f.Advance(id, false)
	if w := within(t, theirs, 5*time.Second); w.err != nil || !w.out.Finished {
		t.Fatalf("finished: %+v %v", w.out, w.err)
	}
}

func TestWaitWakesTheReviewer(t *testing.T) {
	_, me, other := waitEnv(t)
	id := hookStart(t, me, "demo", api.StepDef{ID: "review", Kind: "do", Params: map[string]any{"reviewer": "other"}})
	if w := within(t, waitFor(t, other, slow(id)), 5*time.Second); w.err != nil || w.out.Step.ID != "review" {
		t.Fatalf("reviewer: %+v %v", w.out, w.err)
	}
}

func TestWaitChecksWhenEventsAreLost(t *testing.T) {
	f, me, _ := waitEnv(t)
	id := hookStart(t, me, "demo", api.StepDef{ID: "ok", Kind: "approval"}, api.StepDef{ID: "work"})
	// The stream is up but the event never comes.
	lost := waitFor(t, me, RunbookWaitIn{Run: id, Poll: time.Hour, LivePoll: 100 * time.Millisecond})
	streamUp(t, f, 1)
	f.Advance(id, true)
	if w := within(t, lost, 5*time.Second); w.err != nil || w.out.Step.ID != "work" {
		t.Fatalf("lost event: %+v %v", w.out, w.err)
	}
	// No stream at all, now or later.
	for _, status := range []int{404, 503} {
		f.SetStreamStatus(status)
		id = hookStart(t, me, "demo", api.StepDef{ID: "ok", Kind: "approval"}, api.StepDef{ID: "work"})
		down := waitFor(t, me, RunbookWaitIn{Run: id, Poll: 100 * time.Millisecond, LivePoll: time.Hour, Backoff: 10 * time.Millisecond})
		stillWaiting(t, down)
		f.Advance(id, false)
		if w := within(t, down, 5*time.Second); w.err != nil || w.out.Step.ID != "work" {
			t.Fatalf("stream %d: %+v %v", status, w.out, w.err)
		}
	}
}

func TestWaitEnds(t *testing.T) {
	_, me, _ := waitEnv(t)
	id := hookStart(t, me, "demo", api.StepDef{ID: "ok", Kind: "approval"})
	in := slow(id)
	in.Timeout = 200 * time.Millisecond
	if w := within(t, waitFor(t, me, in), 5*time.Second); !errors.Is(w.err, ErrWaitTimeout) {
		t.Fatalf("timeout: %+v %v", w.out, w.err)
	}
	// A run that is not there is refused, not waited for.
	var p *api.Problem
	if w := within(t, waitFor(t, me, slow("run-00000000-0000-7000-8000-000000000000")), 5*time.Second); !errors.As(w.err, &p) || p.Status != 404 {
		t.Fatalf("missing run: %+v %v", w.out, w.err)
	}
}

// GRS-142: completing or skipping answers what to do now.
func TestStepAnswersNext(t *testing.T) {
	_, me, _ := waitEnv(t)
	id := hookStart(t, me, "demo", api.StepDef{ID: "a"}, api.StepDef{ID: "b"})
	out, err := RunbookStepComplete(me, RunbookStepCompleteIn{RunPick: RunPick{Run: id}, Evidence: []api.Evidence{{Kind: "commit", Ref: "abcdef0"}}})
	if err != nil {
		t.Fatal(err)
	}
	asked, err := RunbookNext(me, RunbookNextIn{Run: id})
	if err != nil {
		t.Fatal(err)
	}
	if out.Next == nil || out.Next.Step.ID != "b" || out.Next.Instructions != asked.Instructions || out.Next.WaitingOn != "agent" {
		t.Fatalf("next %+v, asked %+v", out.Next, asked)
	}
	if out, err = RunbookStepSkip(me, RunbookStepSkipIn{RunPick: RunPick{Run: id}, Reason: "n/a"}); err != nil || !out.Next.Finished {
		t.Fatalf("skip: %+v %v", out, err)
	}
}
