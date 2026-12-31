package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/spf13/cobra"

	"github.com/Syluxso/gears-cli/internal/verbs"
)

// The Factory (GRS-140) is the new name for runbooks; its commands live
// here as they are built.

// Exit codes of gears factory wait, so a script can tell the ends apart.
const (
	exitWaitFinished = 3
	exitWaitTimeout  = 4
)

// ExitError ends the process with Code and no error line: the command has
// already said what happened.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// ExitCode is the process's exit code for err.
func ExitCode(err error) int {
	var e *ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &e):
		return e.Code
	}
	return 1
}

var factoryTimeout time.Duration

var factoryCmd = &cobra.Command{
	Use:   "factory",
	Short: "The Factory: work a run without asking again and again",
}

var factoryWaitCmd = &cobra.Command{
	Use:   "wait [run]",
	Short: "Wait quietly until a run needs this agent, then print what to do",
	Long: `Blocks while the run waits on a person, the system or a reviewer, and ends
when it waits on this agent, printing the step and its instructions. Run it
in the background when runbook_next says to wait: its exit is the wake-up.

It listens to the workspace's live events, with a slow check in case the
stream drops. Omit run for the one running run you own.

Exit codes: 0 the run needs you, 3 the run is finished or stopped,
4 --timeout passed, 1 anything else.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := ctx()
		if err != nil {
			return err
		}
		in := verbs.RunbookWaitIn{Timeout: factoryTimeout, Logf: func(format string, a ...any) {
			fmt.Fprintf(os.Stderr, "gears factory wait: "+format+"\n", a...)
		}}
		if len(args) == 1 {
			in.Run = args[0]
		}
		sctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		out, err := verbs.RunbookWait(sctx, c, in)
		if errors.Is(err, verbs.ErrWaitTimeout) {
			fmt.Fprintf(os.Stderr, "gears factory wait: nothing for you after %s\n", factoryTimeout)
			return &ExitError{Code: exitWaitTimeout}
		}
		if err != nil {
			return err
		}
		if !emit(out) {
			fmt.Println(verbs.NextText(out))
		}
		if out.Finished {
			return &ExitError{Code: exitWaitFinished}
		}
		return nil
	},
}

func init() {
	factoryWaitCmd.Flags().DurationVar(&factoryTimeout, "timeout", 0, "give up after this long, e.g. 30m (default: no limit)")
	factoryCmd.AddCommand(factoryWaitCmd)
	root.AddCommand(factoryCmd)
}
