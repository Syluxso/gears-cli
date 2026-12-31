package fakeapi

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Syluxso/gears-cli/internal/api"
)

// Runs (GRS-56/58): gears-api's runbook surface on an in-memory model.
// A registered runbook (no steps) has steps a and b. Evidence whose ref is
// "missing" is refused as gears-api refuses evidence that does not exist.
// Every change lands in the pull log as table runs, id the uuid part.

var (
	reWsRuns  = regexp.MustCompile(`^/api/v1/workspaces/([^/]+)/runs$`)
	reRun     = regexp.MustCompile(`^/api/v1/runs/([^/]+)$`)
	reRunStep = regexp.MustCompile(`^/api/v1/runs/([^/]+)/steps/([^/]+)/(complete|skip)$`)
	reRunStop = regexp.MustCompile(`^/api/v1/runs/([^/]+)/cancel$`)
	reRunEvts = regexp.MustCompile(`^/api/v1/runs/([^/]+)/events$`)
	reRunNext = regexp.MustCompile(`^/api/v1/runs/([^/]+)/next$`)
	reRunRev  = regexp.MustCompile(`^/api/v1/runs/([^/]+)/review$`)
	reRunClm  = regexp.MustCompile(`^/api/v1/runs/([^/]+)/claim$`)
)

// RunBodies are the request bodies of every run write, in order.
func (s *Server) RunBodies() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.runBodies...)
}

func (s *Server) saveRun(r *api.Run, by string) {
	b, _ := json.Marshal(r)
	s.put("runs", strings.TrimPrefix(r.ID, "run-"), b, "upsert", by)
}

func (s *Server) getRun(id string) *api.Run {
	raw := s.rows["runs"][strings.TrimPrefix(id, "run-")]
	if raw == nil {
		return nil
	}
	var r api.Run
	_ = json.Unmarshal(raw, &r)
	return &r
}

func (s *Server) runs(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if !reWsRuns.MatchString(path) && !reRun.MatchString(path) && !reRunStep.MatchString(path) && !reRunStop.MatchString(path) && !reRunEvts.MatchString(path) &&
		!reRunNext.MatchString(path) && !reRunClm.MatchString(path) && !reRunRev.MatchString(path) {
		return false
	}
	if s.RunsDelay > 0 {
		select {
		case <-time.After(s.RunsDelay):
		case <-r.Context().Done():
			return true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var body map[string]any
	if r.Method == http.MethodPost {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		s.runBodies = append(s.runBodies, body)
	}
	now := time.Now().UTC()
	ok := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	if r.Method == http.MethodPost && s.RunbooksOff {
		problem(w, 501, "gears.runbooks_unavailable", "runbooks are not available on this gears-api")
		return true
	}
	switch {
	case reWsRuns.MatchString(path) && r.Method == http.MethodPost:
		ws := reWsRuns.FindStringSubmatch(path)[1]
		var in api.RunStartIn
		b, _ := json.Marshal(body)
		_ = json.Unmarshal(b, &in)
		s.Starts = append(s.Starts, in)
		steps := in.Steps
		if len(steps) == 0 {
			steps = []api.StepDef{{ID: "a"}, {ID: "b"}}
		}
		run := &api.Run{ID: "run-" + uuid.NewString(), WorkspaceID: ws, Runbook: in.Runbook, Status: "running", CardKey: in.CardKey,
			AgentLabel: in.Agent, OwnerLabel: in.Agent, StartedBy: "u-tester", Version: 1, StartedAt: now, UpdatedAt: now}
		for i, d := range steps {
			kind := d.Kind
			if kind == "" {
				kind = "freeform"
			}
			st := api.RunStep{RunID: run.ID, StepID: d.ID, Position: i + 1, Kind: kind, Title: d.ID, Status: "pending", Evidence: []api.Evidence{},
				Params: d.Params, Executor: "agent"}
			if kind == "card.move" || kind == "card.comment" { // GRS-84: the system's
				st.Executor = "system"
			}
			if i == 0 {
				st.Status, st.StartedAt = "current", &now
				run.CurrentStep = d.ID
			}
			run.Steps = append(run.Steps, st)
		}
		addEvent(run, "run.started", "", in.Agent, now)
		s.saveRun(run, in.Agent)
		ok(http.StatusCreated, api.RunStartOut{Created: true, Run: run})
	case reWsRuns.MatchString(path):
		// GRS-71: filters, newest first, limit and a cursor (an index here).
		q := r.URL.Query()
		status := q.Get("status")
		if status == "active" {
			status = "running"
		}
		out := []api.Run{}
		for id := range s.rows["runs"] {
			run := s.getRun(id)
			if run == nil || (status != "" && run.Status != status) || (q.Get("agent") != "" && run.AgentLabel != q.Get("agent")) ||
				(q.Get("owner") != "" && run.OwnerLabel != q.Get("owner")) ||
				(q.Get("card") != "" && !strings.EqualFold(run.CardKey, q.Get("card"))) ||
				(q.Get("runbook") != "" && run.Runbook != q.Get("runbook") && run.RunbookRef != q.Get("runbook")) {
				continue
			}
			out = append(out, *run)
		}
		sort.Slice(out, func(i, j int) bool {
			if !out[i].StartedAt.Equal(out[j].StartedAt) {
				return out[i].StartedAt.After(out[j].StartedAt)
			}
			return out[i].ID > out[j].ID
		})
		from, _ := strconv.Atoi(q.Get("cursor"))
		if from > len(out) {
			from = len(out)
		}
		out = out[from:]
		if limit, _ := strconv.Atoi(q.Get("limit")); limit > 0 && len(out) > limit {
			out = out[:limit]
			w.Header().Set("X-Next-Cursor", strconv.Itoa(from+limit))
		}
		ok(http.StatusOK, out)
	case reRun.MatchString(path):
		run := s.getRun(reRun.FindStringSubmatch(path)[1])
		if run == nil {
			problem(w, 404, "gears.not_found", "not found")
			return true
		}
		if r.URL.Query().Get("refresh") == "true" && s.RunbooksOff {
			run.Stale, run.Note = true, "not refreshed: runbooks are not available on this gears-api; this is the gears record"
		}
		ok(http.StatusOK, run)
	case reRunNext.MatchString(path): // GRS-87
		s.NextLabels = append(s.NextLabels, r.Header.Get("X-Gears-Label"))
		run := s.getRun(reRunNext.FindStringSubmatch(path)[1])
		if run == nil {
			problem(w, 404, "gears.not_found", "not found")
			return true
		}
		ok(http.StatusOK, nextOf(run))
	case reRunClm.MatchString(path): // GRS-91
		run := s.getRun(reRunClm.FindStringSubmatch(path)[1])
		if run == nil {
			problem(w, 404, "gears.not_found", "not found")
			return true
		}
		var in api.ClaimIn
		b, _ := json.Marshal(body)
		_ = json.Unmarshal(b, &in)
		if run.Status != "running" {
			problem(w, 409, "run.finished", "run is "+run.Status)
			return true
		}
		out := api.ClaimOut{From: run.OwnerLabel, To: in.Agent}
		if run.OwnerLabel != in.Agent {
			out.Claimed = true
			run.OwnerLabel = in.Agent
			addEvent(run, "run.claimed", "", in.Agent, now)
			run.Events[len(run.Events)-1].From, run.Events[len(run.Events)-1].To = out.From, out.To
			s.saveRun(run, in.Agent)
		}
		out.Run = run
		ok(http.StatusOK, out)
	case reRunRev.MatchString(path): // GRS-140; the turn is kept in the step's params
		run := s.getRun(reRunRev.FindStringSubmatch(path)[1])
		if run == nil {
			problem(w, 404, "gears.not_found", "not found")
			return true
		}
		var in api.ReviewIn
		b, _ := json.Marshal(body)
		_ = json.Unmarshal(b, &in)
		for i := range run.Steps {
			st := &run.Steps[i]
			if st.Status != "current" || st.Params["maxRounds"] == nil {
				continue
			}
			round, _ := st.Params["round"].(int)
			if in.Findings != "" {
				st.Params["phase"], st.Params["round"], st.Params["findings"] = "fix", round+1, in.Findings
				run.OwnerLabel = run.AgentLabel
			} else {
				st.Params["phase"] = "review"
			}
			s.saveRun(run, in.Agent)
			ok(http.StatusOK, nextOf(run))
			return true
		}
		problem(w, 409, "step.not_review", "run "+run.ID+" is not on a review step that takes findings")
	case reRunEvts.MatchString(path): // GRS-72
		run := s.getRun(reRunEvts.FindStringSubmatch(path)[1])
		if run == nil {
			problem(w, 404, "gears.not_found", "not found")
			return true
		}
		evs := run.Events
		if evs == nil {
			evs = []api.RunEvent{}
		}
		ok(http.StatusOK, api.RunHistory{RunID: run.ID, Runbook: run.Runbook, Status: run.Status, Version: run.Version, Events: evs})
	case reRunStop.MatchString(path): // GRS-69
		run := s.getRun(reRunStop.FindStringSubmatch(path)[1])
		if run == nil {
			problem(w, 404, "gears.not_found", "not found")
			return true
		}
		var in api.CancelIn
		b, _ := json.Marshal(body)
		_ = json.Unmarshal(b, &in)
		if strings.TrimSpace(in.Reason) == "" {
			problem(w, 400, "gears.bad_request", "stopping a run needs a reason")
			return true
		}
		if run.Status != "running" {
			problem(w, 409, "run.finished", "run is "+run.Status)
			return true
		}
		for i := range run.Steps {
			if run.Steps[i].Status == "current" {
				run.Steps[i].Status, run.Steps[i].FinishedAt, run.Steps[i].DoneLabel = "canceled", &now, in.Agent
			}
		}
		run.Status, run.CurrentStep, run.FinishedAt, run.UpdatedAt = "canceled", "", &now, now
		run.CancelReason, run.CanceledBy, run.CanceledLabel, run.CanceledVia, run.CanceledAt = in.Reason, "u-tester", in.Agent, "gears-api", &now
		run.Version++
		addEvent(run, "run.canceled", "", in.Agent, now)
		run.Events[len(run.Events)-1].Reason = in.Reason
		s.saveRun(run, in.Agent)
		ok(http.StatusOK, run)
	default:
		m := reRunStep.FindStringSubmatch(path)
		run := s.getRun(m[1])
		if run == nil {
			problem(w, 404, "gears.not_found", "not found")
			return true
		}
		var in api.RunStepIn
		b, _ := json.Marshal(body)
		_ = json.Unmarshal(b, &in)
		step := m[2]
		if step == "-" {
			step = run.CurrentStep
		}
		if run.Status != "running" {
			problem(w, 409, "run.finished", "run is "+run.Status)
			return true
		}
		if step != run.CurrentStep {
			problem(w, 409, "step.not_current", "the current step is "+run.CurrentStep)
			return true
		}
		for _, st := range run.Steps {
			if st.StepID != step {
				continue
			}
			if m[3] == "complete" && st.Executor == "system" {
				problem(w, 409, "step.system", "the system does this step ("+st.StepID+" "+st.Kind+"); wait for it, runbook_next shows when it is done")
				return true
			}
			if st.Kind == "approval" || st.Kind == "gate" {
				problem(w, 403, "step.needs_person", "step "+st.StepID+" ("+st.Kind+") needs a person")
				return true
			}
		}
		for _, e := range in.Evidence {
			if e.Ref == "missing" {
				problem(w, 422, "evidence.invalid", "evidence[0]: no "+e.Kind+" missing in workspace")
				return true
			}
		}
		if m[3] == "skip" && strings.TrimSpace(in.Reason) == "" {
			problem(w, 400, "gears.bad_request", "skip needs a reason")
			return true
		}
		idx := 0
		for i := range run.Steps {
			if run.Steps[i].StepID == step {
				idx = i
			}
		}
		st := &run.Steps[idx]
		st.FinishedAt, st.DoneLabel, st.Note = &now, in.Agent, in.Note
		if m[3] == "complete" {
			st.Status, st.Evidence = "completed", in.Evidence
		} else {
			st.Status, st.SkipReason = "skipped", in.Reason
		}
		run.Version++
		if idx+1 < len(run.Steps) {
			run.Steps[idx+1].Status, run.Steps[idx+1].StartedAt = "current", &now
			run.CurrentStep = run.Steps[idx+1].StepID
		} else {
			run.CurrentStep, run.Status, run.FinishedAt = "", "completed", &now
		}
		addEvent(run, "step."+st.Status, st.StepID, in.Agent, now)
		if run.Status == "completed" {
			addEvent(run, "run.completed", "", in.Agent, now)
		}
		s.saveRun(run, in.Agent)
		next := nextOf(run) // GRS-142
		ok(http.StatusOK, api.RunStepOut{RunID: run.ID, StepID: st.StepID, StepStatus: st.Status, RunStatus: run.Status,
			CurrentStep: run.CurrentStep, Version: run.Version, Run: run, Next: next})
	}
	return true
}

// nextOf is gears-api's answer to "what do I do now?" on run.
func nextOf(run *api.Run) *api.RunNext {
	out := &api.RunNext{RunID: run.ID, Runbook: run.Runbook, Status: run.Status, Card: run.CardKey, Total: len(run.Steps), Owner: run.OwnerLabel,
		Version: run.Version}
	for _, st := range run.Steps {
		if st.Status == "completed" || st.Status == "skipped" {
			out.Done++
		}
	}
	out.Progress = strconv.Itoa(out.Done) + "/" + strconv.Itoa(out.Total)
	if run.Status != "running" {
		out.Finished, out.Message = true, "Run "+run.ID+" is "+run.Status+": nothing more to do on it."
		out.Instructions = out.Message
		return out
	}
	for _, st := range run.Steps {
		switch {
		case st.Status == "current":
			out.Step = &api.NextStep{ID: st.StepID, Kind: st.Kind, Title: st.Title, Params: st.Params, Executor: st.Executor, Position: st.Position,
				Ability: api.NextAbility{Title: st.Kind, EvidenceKinds: []string{"commit"}, RequiresEvidence: true}}
			if phase, _ := st.Params["phase"].(string); phase != "" {
				round, _ := st.Params["round"].(int)
				findings, _ := st.Params["findings"].(string)
				out.Step.Review = &api.StepReview{Phase: phase, Round: round, MaxRounds: 3, Findings: findings}
			}
			switch {
			case st.Kind == "card.wait" && st.Params["open"] == true:
				// Test knob: gears-api says the agent works the open cards (GRS-100).
				out.WaitingOn, out.Instructions = "agent", st.Title+": work the open cards; the run moves on by itself."
			case st.Executor == "system" || st.Kind == "card.wait":
				out.WaitingOn, out.Instructions = "system", st.Title+": the system does this; wait, then call runbook_next again."
			case st.Kind == "approval" || st.Kind == "gate":
				out.WaitingOn, out.Instructions = "human", st.Title+": waiting for a person to approve. Do not complete it."
			default:
				out.WaitingOn, out.Instructions = "agent", st.Title+". Then runbook_step_complete with evidence commit."
			}
		case st.Status == "pending":
			out.Next = append(out.Next, st.Title)
		}
	}
	return out
}

// Advance finishes run id's current step as a person or the system does it,
// and sends the event gears-api sends (quiet: no event, as when it is lost).
func (s *Server) Advance(id string, quiet bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run := s.getRun(id)
	now := time.Now().UTC()
	for i := range run.Steps {
		if run.Steps[i].Status != "current" {
			continue
		}
		run.Steps[i].Status, run.Steps[i].FinishedAt = "completed", &now
		if i+1 < len(run.Steps) {
			run.Steps[i+1].Status, run.CurrentStep = "current", run.Steps[i+1].StepID
		} else {
			run.Status, run.CurrentStep, run.FinishedAt = "completed", "", &now
		}
		break
	}
	run.Version++
	s.saveRun(run, "system")
	if !quiet {
		s.broadcast("run.updated", "")
	}
}

// addEvent appends a timeline event (GRS-72) at the run's version.
func addEvent(run *api.Run, typ, step, label string, at time.Time) {
	run.Events = append(run.Events, api.RunEvent{RunID: run.ID, Version: run.Version, Type: typ, StepID: step, Label: label, At: at})
}
