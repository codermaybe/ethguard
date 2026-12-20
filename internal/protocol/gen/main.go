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
	var python string
	for _, name := range []string{"python3.11", "python3", "python"} {
		if path, e := exec.LookPath(name); e == nil {
			if e = exec.CommandContext(ctx, path, "-c", "import sys; sys.exit(0 if sys.version_info[:2] == (3, 11) else 1)").Run(); e == nil {
				python = path
				break
			}
		}
	}
	if python == "" {
		fmt.Fprintln(os.Stderr, "protocol/gen: Python 3.11.x required (other minors are unsupported)")
		os.Exit(1)
	}
	args := append([]string{filepath.Join(dir, "internal", "protocol", "gen", "generate.py")}, os.Args[1:]...)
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
