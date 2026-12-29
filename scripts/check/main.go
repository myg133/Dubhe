package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

type gateStep struct {
	name            string
	args            []string
	failOnAnyOutput bool
}

func main() {
	os.Exit(run())
}

func run() int {
	skipDemo := flag.Bool("skip-demo", false, "skip run-demo end-to-end gate")
	withRace := flag.Bool("race", false, "also run go test -race")
	flag.Parse()
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "check:", err)
		return 1
	}
	if _, statErr := os.Stat(filepath.Join(root, "go.mod")); statErr != nil {
		fmt.Fprintln(os.Stderr, "check: run from repository root (go.mod not found)")
		return 1
	}
	steps := []gateStep{
		{name: "generate", args: []string{"go", "run", "./scripts/generate"}},
		{name: "gofmt", args: []string{"gofmt", "-l", "."}, failOnAnyOutput: true},
		{name: "go vet", args: []string{"go", "vet", "./..."}},
		{name: "go test", args: []string{"go", "test", "./...", "-count=1", "-timeout", "240s"}},
		{name: "checkimports", args: []string{"go", "run", "./tools/checkimports"}},
		{name: "commentlint selftest", args: []string{"go", "run", "./tools/commentlint", "--selftest"}},
		{name: "commentlint", args: []string{"go", "run", "./tools/commentlint"}},
		{name: "commentlint build tree", args: []string{"go", "run", "./tools/commentlint", "--include-build"}},
		{name: "complexity", args: []string{"go", "run", "./tools/complexitycheck"}},
		{name: "eval", args: []string{"go", "run", "./cmd/agentos-eval"}},
	}
	if *withRace {
		steps = append(steps, gateStep{name: "go test -race", args: []string{"go", "test", "-race", "./...", "-count=1"}})
	}
	if !*skipDemo {
		steps = append(steps, gateStep{name: "run-demo", args: []string{"go", "run", "./scripts/run-demo"}})
	}
	for _, s := range steps {
		fmt.Printf("[check] %s\n", s.name)
		cmd := exec.Command(s.args[0], s.args[1:]...)
		cmd.Dir = root
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		runErr := cmd.Run()
		text := out.String()
		if s.failOnAnyOutput {
			if runErr != nil {
				fmt.Fprintf(os.Stderr, "[check] %s failed: %v\n%s\n", s.name, runErr, text)
				return 1
			}
			if len(bytes.TrimSpace(out.Bytes())) > 0 {
				fmt.Fprintf(os.Stderr, "[check] %s reported files:\n%s\n", s.name, text)
				return 1
			}
			continue
		}
		if runErr != nil {
			fmt.Fprintf(os.Stderr, "[check] %s failed: %v\n%s\n", s.name, runErr, text)
			return 1
		}
		fmt.Print(text)
	}
	fmt.Println("[check] PASS")
	return 0
}
