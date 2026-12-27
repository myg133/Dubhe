package main

import (
	"flag"
	"fmt"
	"os"

	"agentos/tools/commentstrip/strip"
)

func main() {
	os.Exit(run())
}

func run() int {
	write := flag.Bool("w", false, "write stripped source back to file")
	flag.Parse()
	files := flag.Args()
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "commentstrip: no input files")
		return 2
	}
	code := 0
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "commentstrip:", err)
			code = 1
			continue
		}
		out, err := strip.StripGo(path, src)
		if err != nil {
			fmt.Fprintln(os.Stderr, "commentstrip:", err)
			code = 1
			continue
		}
		if *write {
			if err := os.WriteFile(path, out, 0o644); err != nil {
				fmt.Fprintln(os.Stderr, "commentstrip:", err)
				code = 1
				continue
			}
			continue
		}
		if _, err := os.Stdout.Write(out); err != nil {
			fmt.Fprintln(os.Stderr, "commentstrip:", err)
			code = 1
		}
	}
	return code
}
