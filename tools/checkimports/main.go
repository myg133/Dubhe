package main

import (
	"flag"
	"fmt"
	"os"

	"agentos/tools/checkimports/check"
)

func main() {
	os.Exit(run())
}

func run() int {
	root := flag.String("root", ".", "repository root")
	flag.Parse()
	violations, count, err := check.Run(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "checkimports:", err)
		return 2
	}
	for _, v := range violations {
		fmt.Println(v.String())
	}
	if len(violations) > 0 {
		fmt.Fprintf(os.Stderr, "checkimports: %d violation(s)\n", len(violations))
		return 1
	}
	fmt.Printf("checkimports: ok (%d module packages, core identifiers clean)\n", count)
	return 0
}
