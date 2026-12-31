package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Syluxso/gears-cli/internal/verbs"
)

// archCmd shows the architecture that applies where you are (GRS-147).
var archCmd = &cobra.Command{
	Use:     "arch",
	Aliases: []string{"architecture"},
	Short:   "Show the architecture that applies here (archio files)",
	Long: `In a repo, its archio.arch.md; at the workspace root, archio.system.md.
gears status shows the same. Edit the file where it is: the copy every other
platform reads, {project}--archio.*.md, follows on the next sync.

arch--primary.md is deprecated: nothing writes or shows it any more. One that
exists is kept until you run gears artifact delete arch--primary.md.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := ctx()
		if err != nil {
			return err
		}
		out, err := verbs.Arch(c, verbs.ArchIn{})
		if err != nil {
			return err
		}
		if emit(out) {
			return nil
		}
		if out.Missing {
			printArch(os.Stdout, *out, 0, style{})
			return nil
		}
		fmt.Print(out.Body)
		if !strings.HasSuffix(out.Body, "\n") {
			fmt.Println()
		}
		return nil
	},
}

func init() { root.AddCommand(archCmd) }
