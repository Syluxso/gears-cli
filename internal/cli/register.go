package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Syluxso/gears-cli/internal/verbs"
)

// registerHere is the first run in a project that already lives on this
// machine (GRS-137): no workspace here or above, and a person to ask. They
// name the directory (this one by default), see its full path and agree to
// it; it becomes a workspace whose one project is itself, with nothing
// moved. A no, or no answer, ends with the error that brought us here.
func registerHere(notBound error) (verbs.Ctx, error) {
	cwd := mustCwd()
	fmt.Fprintf(os.Stderr, "No Gears workspace here or above.\nProject path to register [%s]: ", cwd)
	line, err := stdin.ReadString('\n')
	path := strings.Trim(strings.TrimSpace(line), `"`)
	if path == "" {
		if err != nil {
			fmt.Fprintln(os.Stderr)
			return verbs.Ctx{}, notBound
		}
		path = cwd
	}
	dir, err := filepath.Abs(path)
	if err != nil {
		return verbs.Ctx{}, err
	}
	if !dirExists(dir) {
		return verbs.Ctx{}, fmt.Errorf("%s is not a directory", dir)
	}
	if !confirm("Register " + dir + "?") {
		return verbs.Ctx{}, notBound
	}
	old := initHere
	initHere = true
	defer func() { initHere = old }()
	if err := initAt(dir); err != nil {
		return verbs.Ctx{}, err
	}
	fmt.Println()
	return ctxAt(dir)
}
