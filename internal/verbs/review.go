package verbs

import (
	"errors"
	"strings"

	"github.com/Syluxso/gears-cli/internal/api"
)

// RunbookReviewIn is one turn of a review's fix loop (GRS-140); the same
// arguments as the remote MCP's runbook_review.
type RunbookReviewIn struct {
	Run      string `json:"run,omitempty" jsonschema:"Run id (run-<uuid>, or a prefix of a cached one). Omit for the one running run you own."`
	Findings string `json:"findings,omitempty" jsonschema:"The reviewer: what must change. Sends the work back to the developer."`
	Fixed    string `json:"fixed,omitempty" jsonschema:"The developer: what was changed for the findings, after pushing. Asks for the next review."`
	AgentOpt
}

// RunbookReview sends findings to the developer, or the developer's answer to
// the reviewer. A clean review is not this: it completes the step.
func RunbookReview(c Ctx, in RunbookReviewIn) (*api.RunNext, error) {
	findings, fixed := strings.TrimSpace(in.Findings), strings.TrimSpace(in.Fixed)
	if (findings == "") == (fixed == "") {
		return nil, errors.New("give findings (the reviewer: what must change) or fixed (the developer: what was changed), one of them")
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
	ctx, cancel := runCtx()
	defer cancel()
	return cl.ReviewRun(ctx, id, api.ReviewIn{Findings: findings, Fixed: fixed, Agent: agent})
}
