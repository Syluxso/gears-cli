package verbs

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Syluxso/gears-cli/internal/api"
)

// gears factory wait (GRS-141): sit quietly until a run needs this agent.
// An agent told "wait" by runbook_next runs it in the background and is
// woken by its exit, instead of asking again and again. It listens to the
// workspace's live events and asks gears-api after each one; a slow check
// covers a dropped stream and changes that send no event.

// ErrWaitTimeout: the run did not need this agent within the timeout.
var ErrWaitTimeout = errors.New("the run did not need you in time")

// RunbookWaitIn is what to wait for.
type RunbookWaitIn struct {
	Run     string
	Timeout time.Duration // 0: no limit
	AgentOpt
	// Test knobs: the check while the stream is up (2m), while it is down or
	// the step is an ask (30s), the first reconnect wait (3s), and the pause
	// that folds a burst of events into one check (300ms).
	LivePoll, Poll, Backoff, Settle time.Duration
	// Logf hears connection trouble; nil is silent.
	Logf func(format string, args ...any)
}

func orDuration(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

// RunbookWait returns when the run waits on this agent, or is finished
// (out.Finished). It answers ErrWaitTimeout after in.Timeout, ctx's error
// when ctx ends, and gears-api's refusal when asking again will not help.
func RunbookWait(ctx context.Context, c Ctx, in RunbookWaitIn) (*api.RunNext, error) {
	in.LivePoll, in.Poll = orDuration(in.LivePoll, 2*time.Minute), orDuration(in.Poll, 30*time.Second)
	in.Backoff, in.Settle = orDuration(in.Backoff, 3*time.Second), orDuration(in.Settle, 300*time.Millisecond)
	if in.Logf == nil {
		in.Logf = func(string, ...any) {}
	}
	cl, err := runsClient()
	if err != nil {
		return nil, err
	}
	agent := c.agentOr(in.Agent)
	id, err := c.pickRun(cl, in.Run, agent)
	if err != nil {
		return nil, err
	}
	ws, err := c.runsWorkspace()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	events := make(chan struct{}, 1)
	live := make(chan bool, 8)
	go waitStream(ctx, cl, ws, agent, in, events, live)

	var deadline <-chan time.Time
	if in.Timeout > 0 {
		t := time.NewTimer(in.Timeout)
		defer t.Stop()
		deadline = t.C
	}
	streaming, quiet := false, ""
	for {
		next, err := askNext(ctx, cl, id, agent)
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case err != nil:
			if settled(err) {
				return nil, err
			}
			if m := err.Error(); m != quiet {
				quiet = m
				in.Logf("%s; still waiting", m)
			}
		case next.Finished || needsAgent(next, agent):
			return next, nil
		default:
			quiet = ""
		}
		every := in.Poll
		if streaming && err == nil && (next.Step == nil || next.Step.Kind != "ask") {
			every = in.LivePoll // an answered ask sends no event
		}
		poll := time.NewTimer(every)
		select {
		case <-ctx.Done():
		case <-deadline:
			poll.Stop()
			return next, ErrWaitTimeout
		case <-poll.C:
		case streaming = <-live:
		case <-events:
			select { // let a burst finish
			case <-ctx.Done():
			case <-time.After(in.Settle):
			}
			select {
			case <-events:
			default:
			}
		}
		poll.Stop()
	}
}

func askNext(ctx context.Context, cl *api.Client, id, agent string) (*api.RunNext, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return cl.NextRun(ctx, id, agent)
}

// settled: gears-api refused in a way that asking again will not change.
func settled(err error) bool {
	var p *api.Problem
	return errors.As(err, &p) && p.Status >= 400 && p.Status < 500 && p.Status != 408 && p.Status != 429
}

// needsAgent: the run waits on this agent. A run waiting on "agent" waits
// on its owner, except a step another agent must review (GRS-102): any label
// gears-api names as the reviewer may take that one.
func needsAgent(n *api.RunNext, agent string) bool {
	if n.WaitingOn != "agent" {
		return false
	}
	if n.Owner == "" || n.Owner == agent {
		return true
	}
	if n.Step == nil {
		return false
	}
	r, _ := n.Step.Params["reviewer"].(string)
	return strings.EqualFold(r, "other")
}

// waitStream holds the workspace's live events open and signals on each
// one. live says when the stream comes up or goes down.
func waitStream(ctx context.Context, cl *api.Client, ws, agent string, in RunbookWaitIn, events chan<- struct{}, live chan<- bool) {
	say := func(up bool) {
		select {
		case live <- up:
		case <-ctx.Done():
		}
	}
	wait := in.Backoff
	for ctx.Err() == nil {
		body, err := cl.BoardEventsAs(ctx, ws, api.StreamHello{Label: agent})
		if err == nil {
			wait = in.Backoff
			say(true) // also checks once: something may have changed meanwhile
			sc := bufio.NewScanner(body)
			sc.Buffer(make([]byte, 64<<10), 1<<20)
			for sc.Scan() {
				if strings.HasPrefix(sc.Text(), "data:") {
					select {
					case events <- struct{}{}:
					default:
					}
				}
			}
			body.Close()
			if ctx.Err() != nil {
				return
			}
			say(false)
		} else {
			var se *api.StreamError
			if errors.As(err, &se) && se.Permanent() {
				in.Logf("no live events here (%d); checking every %s", se.Status, in.Poll)
				return
			}
			in.Logf("live events: %v", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(wait*2, time.Minute)
	}
}

// NextText is an answer to "what now?" in one line, for a woken agent.
func NextText(n *api.RunNext) string {
	if n.Finished {
		return n.Message
	}
	title := ""
	if n.Step != nil {
		if title = n.Step.Title; title == "" {
			title = n.Step.ID
		}
	}
	return fmt.Sprintf("Run %s needs you: %s. %s", n.RunID, title, n.Instructions)
}
