package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

// Tools Gears hosts but does not contain (GRS-139). The first is archio, a
// standalone protocol and CLI: Gears knows how to install and run it, and
// it knows nothing of Gears.

// tool is one program gears import can install.
type tool struct {
	name   string
	module string // what go install takes
	about  string
}

// tools are the names gears import accepts; never a URL.
var tools = map[string]tool{
	"archio": {name: "archio", module: "github.com/Syluxso/archio-cli/cmd/archio@latest", about: "https://archio.me"},
}

func toolNames() string {
	var names []string
	for n := range tools {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// find is the tool's binary: on PATH, else where go install puts it.
func (t tool) find() (string, bool) {
	if p, err := exec.LookPath(t.name); err == nil {
		return p, true
	}
	name := t.name
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, dir := range goBins() {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, true
		}
	}
	return "", false
}

// goBins are the directories go install may write to.
func goBins() []string {
	out, err := exec.Command("go", "env", "GOBIN", "GOPATH").Output()
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
	if b := strings.TrimSpace(lines[0]); b != "" {
		return []string{b}
	}
	var dirs []string
	if len(lines) > 1 {
		for _, p := range filepath.SplitList(strings.TrimSpace(lines[1])) {
			dirs = append(dirs, filepath.Join(p, "bin"))
		}
	}
	return dirs
}

// install puts the tool on this machine and answers where it is.
func (t tool) install() (string, error) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return "", fmt.Errorf("installing %s needs Go (https://go.dev/dl), and go is not on PATH; or install %s yourself: %s", t.name, t.name, t.about)
	}
	fmt.Fprintf(os.Stderr, "installing %s: go install %s\n", t.name, t.module)
	cmd := exec.Command(goBin, "install", t.module)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go install %s: %w", t.module, err)
	}
	p, ok := t.find()
	if !ok {
		return "", fmt.Errorf("go install finished, but %s was not found on PATH or in Go's bin directory", t.name)
	}
	return p, nil
}

// version is what the binary says it is; it also proves that it runs.
func (t tool) version(path string) (string, error) {
	out, err := exec.Command(path, "--version").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s does not run: %w", path, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// ensure is the tool's path, offering to install it when a person is there
// to answer. An agent is told what to run: nothing installs unasked.
func (t tool) ensure() (string, error) {
	if p, ok := t.find(); ok {
		return p, nil
	}
	if !stdinIsTerminal() {
		return "", fmt.Errorf("%s is not installed; run gears import %s", t.name, t.name)
	}
	if !confirm(fmt.Sprintf("%s is not installed. Install it now?", t.name)) {
		return "", fmt.Errorf("%s is not installed", t.name)
	}
	return t.install()
}

// run hands args to the tool as they are, in this directory, and ends with
// its exit code.
func (t tool) run(args []string) error {
	path, err := t.ensure()
	if err != nil {
		return err
	}
	cmd := exec.Command(path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	var ended *exec.ExitError
	if errors.As(err, &ended) {
		code := ended.ExitCode()
		if code < 0 { // killed by a signal
			code = 1
		}
		return &ExitError{Code: code}
	}
	return err
}

// confirm asks a yes or no question on stderr; Enter is yes, no answer no.
func confirm(question string) bool {
	fmt.Fprint(os.Stderr, question+" [Y/n] ")
	line, err := stdin.ReadString('\n')
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes" || (a == "" && err == nil)
}

var importCmd = &cobra.Command{
	Use:   "import <tool>",
	Short: "Install a tool Gears works with (archio), if it is not here yet",
	Long: `Installs a tool Gears works with and checks that it runs. Already installed,
it only says so. Known tools: archio (https://archio.me), then used as
gears archio <command>.

It installs the program only. To set a repo up, run gears archio init in it.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		t, ok := tools[strings.ToLower(strings.TrimSpace(args[0]))]
		if !ok {
			return fmt.Errorf("no tool %q; gears import knows: %s", args[0], toolNames())
		}
		path, found := t.find()
		if !found {
			var err error
			if path, err = t.install(); err != nil {
				return err
			}
		}
		v, err := t.version(path)
		if err != nil {
			return err
		}
		if emit(map[string]any{"tool": t.name, "path": path, "version": v, "installed": !found}) {
			return nil
		}
		if found {
			fmt.Printf("%s is already installed: %s (%s)\n", t.name, v, path)
		} else {
			fmt.Printf("installed %s (%s)\n", v, path)
		}
		return nil
	},
}

var archioCmd = &cobra.Command{
	Use:   "archio <command>",
	Short: "Run archio, the architecture protocol's CLI (gears import archio installs it)",
	Long: `Runs archio <command> in this directory with the same output and exit code:
gears archio health is archio health.`,
	DisableFlagParsing: true, // every flag is archio's, --help included
	RunE: func(cmd *cobra.Command, args []string) error {
		return tools["archio"].run(args)
	},
}

func init() {
	root.AddCommand(importCmd, archioCmd)
}
