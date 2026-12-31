package cli

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeTool is one program that is both sides of gears import: named go it
// answers go env and, for go install, copies itself to GOBIN as archio;
// named archio it echoes its arguments and exits 3 for "fail".
const fakeTool = `package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	self, _ := os.Executable()
	args := os.Args[1:]
	if strings.HasPrefix(filepath.Base(self), "go") {
		if args[0] == "env" {
			fmt.Println(os.Getenv("FAKE_GOBIN"))
			fmt.Println("")
			return
		}
		b, _ := os.ReadFile(self)
		if err := os.WriteFile(filepath.Join(os.Getenv("FAKE_GOBIN"), "archio"+filepath.Ext(self)), b, 0o755); err != nil {
			panic(err)
		}
		fmt.Println("asked for", args[1])
		return
	}
	if args[0] == "--version" {
		fmt.Println("archio version 9.9.9")
		return
	}
	wd, _ := os.Getwd()
	fmt.Printf("%s|%s\n", filepath.Base(wd), strings.Join(args, "|"))
	if args[0] == "fail" {
		os.Exit(3)
	}
}
`

// toolEnv leaves only the fake go on PATH and answers the empty GOBIN.
func toolEnv(t *testing.T) string {
	t.Helper()
	src, path, gobin := t.TempDir(), t.TempDir(), t.TempDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	if err := os.WriteFile(filepath.Join(src, "main.go"), []byte(fakeTool), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", filepath.Join(path, "go"+ext), filepath.Join(src, "main.go")).CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	t.Setenv("PATH", path)
	t.Setenv("FAKE_GOBIN", gobin)
	return gobin
}

// printed is what f wrote to stdout.
func printed(t *testing.T, f func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	ferr := f()
	os.Stdout = old
	w.Close()
	b, _ := io.ReadAll(r)
	return strings.TrimSpace(string(b)), ferr
}

// GRS-139: gears import archio installs once; gears archio is archio.
func TestImportAndRunArchio(t *testing.T) {
	gobin := toolEnv(t)
	setInput(t, false, "")
	dir := t.TempDir()

	// An agent is told what to run; nothing installs by itself.
	err := runIn(t, dir, "archio", "health")
	if err == nil || !strings.Contains(err.Error(), "run gears import archio") {
		t.Fatalf("missing: %v", err)
	}
	if left, _ := os.ReadDir(gobin); len(left) != 0 {
		t.Fatal("installed unasked")
	}
	if err := runIn(t, dir, "import", "https://example.com/x"); err == nil || !strings.Contains(err.Error(), "knows: archio") {
		t.Fatalf("a URL: %v", err)
	}

	out, err := printed(t, func() error { return runIn(t, dir, "import", "archio") })
	if err != nil || !strings.HasPrefix(out, "installed archio version 9.9.9") {
		t.Fatalf("import: %q %v", out, err)
	}
	out, err = printed(t, func() error { return runIn(t, dir, "import", "archio") })
	if err != nil || !strings.HasPrefix(out, "archio is already installed") {
		t.Fatalf("import again: %q %v", out, err)
	}

	// Arguments, directory and exit code are archio's.
	out, err = printed(t, func() error { return runIn(t, dir, "archio", "audit", "--base", "main", "--json", "-a") })
	if err != nil || out != filepath.Base(dir)+"|audit|--base|main|--json|-a" {
		t.Fatalf("passed on: %q %v", out, err)
	}
	var code *ExitError
	if _, err = printed(t, func() error { return runIn(t, dir, "archio", "fail") }); !errors.As(err, &code) || ExitCode(err) != 3 {
		t.Fatalf("exit code: %v", err)
	}
}

// A person at the terminal is asked first.
func TestArchioOffersInstall(t *testing.T) {
	gobin := toolEnv(t)
	dir := t.TempDir()
	setInput(t, true, "n\n")
	if err := runIn(t, dir, "archio", "health"); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("no: %v", err)
	}
	if left, _ := os.ReadDir(gobin); len(left) != 0 {
		t.Fatal("installed after a no")
	}
	setInput(t, true, "\n")
	out, err := printed(t, func() error { return runIn(t, dir, "archio", "health") })
	if err != nil || out != filepath.Base(dir)+"|health" {
		t.Fatalf("yes: %q %v", out, err)
	}
}
