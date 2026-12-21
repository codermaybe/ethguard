//go:build ignore

// Command release_matrix lists the literal names and targets from .goreleaser.yaml
// using only the Go standard library so publish verification needs no module downloads.
package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

type buildSpec struct {
	id      string
	binary  string
	targets []string
}

func main() {
	f, err := os.Open(".goreleaser.yaml")
	if err != nil {
		fatal(err)
	}
	defer f.Close()

	var builds []buildSpec
	inBuilds := false
	inTargets := false
	var current *buildSpec

	flush := func() {
		if current != nil {
			builds = append(builds, *current)
			current = nil
		}
		inTargets = false
	}

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		raw := stripComment(scanner.Text())
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		if indent == 0 {
			if inBuilds {
				flush()
				inBuilds = false
			}
			if trimmed == "builds:" {
				inBuilds = true
			}
			continue
		}
		if !inBuilds {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") && indent <= 2 {
			flush()
			current = &buildSpec{}
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
			if rest != "" {
				parseBuildField(current, rest, &inTargets)
			}
			continue
		}
		if current == nil {
			continue
		}
		if inTargets && strings.HasPrefix(trimmed, "- ") {
			target := unquote(strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
			if target != "" {
				current.targets = append(current.targets, target)
			}
			continue
		}
		inTargets = false
		parseBuildField(current, trimmed, &inTargets)
	}
	if err := scanner.Err(); err != nil {
		fatal(err)
	}
	flush()

	if len(builds) == 0 {
		fatal(fmt.Errorf("empty build matrix"))
	}
	seen := make(map[string]bool)
	for _, b := range builds {
		if b.id == "" || b.binary == "" || len(b.targets) == 0 {
			fatal(fmt.Errorf("each build needs an id, binary and targets: %+v", b))
		}
		for _, target := range b.targets {
			if target == "" {
				fatal(fmt.Errorf("empty target for %s", b.id))
			}
			asset := b.binary + "_" + target
			if seen[asset] {
				fatal(fmt.Errorf("duplicate release asset %s", asset))
			}
			seen[asset] = true
			fmt.Printf("%s\t%s\t%s\n", b.binary, target, b.id)
		}
	}
}

func parseBuildField(b *buildSpec, line string, inTargets *bool) {
	key, val, ok := strings.Cut(line, ":")
	if !ok {
		return
	}
	key = strings.TrimSpace(key)
	val = strings.TrimSpace(val)
	switch key {
	case "id":
		b.id = unquote(val)
	case "binary":
		b.binary = unquote(val)
	case "targets":
		if val == "" {
			*inTargets = true
			return
		}
		if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
			inner := strings.TrimSpace(val[1 : len(val)-1])
			if inner == "" {
				return
			}
			for _, item := range strings.Split(inner, ",") {
				target := unquote(strings.TrimSpace(item))
				if target != "" {
					b.targets = append(b.targets, target)
				}
			}
		}
	}
}

func stripComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '#':
			if i == 0 || line[i-1] == ' ' || line[i-1] == '\t' {
				return line[:i]
			}
		}
	}
	return line
}

func unquote(s string) string {
	if len(s) >= 2 && ((s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"')) {
		return s[1 : len(s)-1]
	}
	return s
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "release_matrix:", err)
	os.Exit(1)
}
