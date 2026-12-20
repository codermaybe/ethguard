// Command gen runs the offline official-source compiler with Python 3.11.x.
// Python is a build-time tool only; native production packages do not invoke it.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	dir, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	for {
		if _, e := os.Stat(filepath.Join(dir, "internal", "protocol", "gen", "generate.py")); e == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			fmt.Fprintln(os.Stderr, "protocol/gen: repository root not found")
			os.Exit(1)
		}
		dir = parent
	}
	python := os.Getenv("ETHGUARD_PYTHON311")
	if python != "" {
		if err := checkPython(ctx, python); err != nil {
			fmt.Fprintf(os.Stderr, "protocol/gen: ETHGUARD_PYTHON311 must point to CPython 3.11.x: %s\n", python)
			os.Exit(1)
		}
	} else {
		for _, name := range []string{"python3.11", "python3", "python"} {
			path, e := exec.LookPath(name)
			if e == nil && checkPython(ctx, path) == nil {
				python = path
				break
			}
		}
	}
	if python == "" {
		fmt.Fprintln(os.Stderr, "protocol/gen: CPython 3.11.x required (other versions and implementations are unsupported)")
		os.Exit(1)
	}
	if len(os.Args) == 2 && os.Args[1] == "--print-python" {
		fmt.Println(python)
		return
	}
	args := append([]string{filepath.Join("internal", "protocol", "gen", "generate.py")}, os.Args[1:]...)
	cmd := exec.CommandContext(ctx, python, args...)
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err = cmd.Run(); err != nil {
		var code *exec.ExitError
		if errors.As(err, &code) {
			os.Exit(code.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func checkPython(ctx context.Context, path string) error {
	return exec.CommandContext(ctx, path, "-c", "import sys; sys.exit(0 if sys.implementation.name == 'cpython' and sys.version_info[:2] == (3, 11) else 1)").Run()
}
