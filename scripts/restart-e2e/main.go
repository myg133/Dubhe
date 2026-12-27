package main

import (
	"fmt"
	"os"
	"os/exec"
)

func main() {
	os.Exit(run())
}

func run() int {
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "restart-e2e:", err)
		return 1
	}
	if err := runGo(root, "generate", "run", "./scripts/generate"); err != nil {
		fmt.Fprintln(os.Stderr, "restart-e2e:", err)
		return 1
	}
	if err := runGo(root, "runner", "run", "./scripts/restart-e2e/runner"); err != nil {
		fmt.Fprintln(os.Stderr, "restart-e2e:", err)
		return 1
	}
	return 0
}

func runGo(root, name string, args ...string) error {
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}
