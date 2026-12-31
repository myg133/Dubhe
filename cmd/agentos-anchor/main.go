package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"agentos/anchor/lint"
	"agentos/anchor/scaffold"
)

func splitFlagsAndPositional(args []string, valueFlags map[string]bool) ([]string, []string) {
	var flagArgs, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flagArgs = append(flagArgs, a)
			name := strings.TrimLeft(a, "-")
			if idx := strings.Index(name, "="); idx >= 0 {
				continue
			}
			if valueFlags[name] && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		positional = append(positional, a)
	}
	return flagArgs, positional
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		usage()
		return 2
	}
	switch args[0] {
	case "new":
		return runNew(args[1:])
	case "template":
		return runTemplate(args[1:])
	case "skill":
		return runSkill(args[1:])
	case "version", "--version", "-v":
		fmt.Println(lint.LinterVersion)
		return 0
	case "help", "--help", "-h":
		usage()
		return 0
	default:
		fmt.Fprintln(os.Stderr, "anchor: unknown command", args[0])
		usage()
		return 2
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage:")
	fmt.Fprintln(os.Stderr, "  anchor new --kind <os|middleware|business> --template <systemd|nonsystemd|redis|pgsql|openapi|sql|cli|ui|blank> --id <id> --system <system> --dept <dept> --out <dir> [--module <go_module>] [--spec <file>] [--base-url <url>] [--aggregate-by-tag] [--response-whitelist] [--sql-templates <dir>] [--cli-commands <dir>] [--port <n>] [--with-desktop] [--shadow] [--force] [--dry-run] [--json]")
	fmt.Fprintln(os.Stderr, "  anchor template list [--json]")
	fmt.Fprintln(os.Stderr, "  anchor template show <template> [--json]")
	fmt.Fprintln(os.Stderr, "  anchor skill lint <skill_dir> [--strict] [--json] [--with-desktop] [--anchor-config <file>] [--digest-store <dir>]")
}

func printJSON(v any) int {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "anchor: encode json:", err)
		return 2
	}
	fmt.Println(string(raw))
	return 0
}

func runNew(args []string) int {
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	var opts scaffold.Options
	fs.StringVar(&opts.Kind, "kind", "", "anchor kind")
	fs.StringVar(&opts.Template, "template", "", "template id")
	fs.StringVar(&opts.ID, "id", "", "anchor id")
	fs.StringVar(&opts.System, "system", "", "system tool prefix")
	fs.StringVar(&opts.Dept, "dept", "", "owner dept")
	fs.StringVar(&opts.Out, "out", "", "output directory")
	fs.StringVar(&opts.Module, "module", "", "go module path")
	fs.StringVar(&opts.Spec, "spec", "", "OpenAPI/Swagger spec file")
	fs.StringVar(&opts.BaseURL, "base-url", "", "OpenAPI base URL")
	fs.StringVar(&opts.SQLTemplates, "sql-templates", "", "controlled SQL template manifest file or directory")
	fs.StringVar(&opts.CLICommands, "cli-commands", "", "controlled CLI command manifest file or directory")
	fs.IntVar(&opts.Port, "port", 0, "MCP listen port (0 = auto)")
	fs.BoolVar(&opts.WithDesktop, "with-desktop", false, "generate desktop capability placeholder")
	fs.BoolVar(&opts.AggregateByTag, "aggregate-by-tag", false, "generate extra multi-step draft skills per OpenAPI primary tag")
	fs.BoolVar(&opts.ResponseWhitelist, "response-whitelist", false, "return only whitelisted scalar response fields for OpenAPI tools")
	fs.BoolVar(&opts.Shadow, "shadow", false, "enable shadow mode config")
	fs.BoolVar(&opts.Force, "force", false, "overwrite non-empty target")
	fs.BoolVar(&opts.DryRun, "dry-run", false, "print planned files without writing")
	fs.BoolVar(&opts.JSON, "json", false, "print json result")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	res, exitErr := scaffold.New(opts)
	if exitErr != nil {
		fmt.Fprintln(os.Stderr, "anchor new:", exitErr.Message)
		return exitErr.Code
	}
	if opts.JSON {
		return printJSON(res)
	}
	if opts.DryRun {
		fmt.Printf("dry-run anchor %s (%s) dir=%s mcp_port=%d health_port=%d\n", res.AnchorID, res.Template, res.Dir, res.Port, res.HealthPort)
		for _, f := range res.Files {
			fmt.Println("would generate:", f)
		}
		for _, w := range res.Warnings {
			fmt.Println("warning:", w)
		}
		return 0
	}
	fmt.Printf("generated anchor %s (%s) at %s\n", res.AnchorID, res.Template, res.Dir)
	fmt.Printf("mcp_port=%d health_port=%d files=%d self_check=%s\n", res.Port, res.HealthPort, len(res.Files), res.SelfCheck)
	for _, w := range res.Warnings {
		fmt.Println("warning:", w)
	}
	return 0
}

func runTemplate(args []string) int {
	if len(args) == 0 {
		usage()
		return 2
	}
	if args[0] == "list" {
		fs := flag.NewFlagSet("template list", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "print json")
		_ = fs.Parse(args[1:])
		list := scaffold.TemplateList()
		if *asJSON {
			return printJSON(list)
		}
		for _, t := range list {
			fmt.Printf("%s\t%s\t%s\n", t.ID, t.Kind, t.Description)
		}
		return 0
	}
	if args[0] == "show" {
		fs := flag.NewFlagSet("template show", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "print json")
		flagArgs, positional := splitFlagsAndPositional(args[1:], map[string]bool{})
		_ = fs.Parse(flagArgs)
		if len(positional) != 1 {
			fmt.Fprintln(os.Stderr, "anchor template show: template id required")
			return 2
		}
		t, ok := scaffold.FindTemplate(positional[0])
		if !ok {
			fmt.Fprintln(os.Stderr, "anchor template show: unknown template", positional[0])
			return 2
		}
		if *asJSON {
			return printJSON(t)
		}
		fmt.Printf("id: %s\nkind: %s\ndescription: %s\n", t.ID, t.Kind, t.Description)
		return 0
	}
	fmt.Fprintln(os.Stderr, "anchor template: unknown action", args[0])
	return 2
}

func runSkill(args []string) int {
	if len(args) == 0 || args[0] != "lint" {
		fmt.Fprintln(os.Stderr, "anchor skill: expected subcommand lint")
		return 2
	}
	fs := flag.NewFlagSet("skill lint", flag.ContinueOnError)
	var opts lint.Options
	fs.BoolVar(&opts.Strict, "strict", false, "treat warnings as errors")
	fs.BoolVar(&opts.WithDesktop, "with-desktop", false, "enable desktop territory checks (LINT-18)")
	fs.StringVar(&opts.ConfigPath, "anchor-config", "", "path to touchpoint.json for tool contract checks")
	fs.StringVar(&opts.DigestStore, "digest-store", "", "path to installed skill store for immutable digest check")
	asJSON := fs.Bool("json", false, "print json report")
	flagArgs, positional := splitFlagsAndPositional(args[1:], map[string]bool{"anchor-config": true, "digest-store": true})
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if len(positional) != 1 {
		fmt.Fprintln(os.Stderr, "anchor skill lint: exactly one skill directory or anchor directory required")
		return 2
	}
	rep, err := lint.Lint(positional[0], opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "anchor skill lint:", err)
		return 2
	}
	if *asJSON {
		printJSON(rep)
	} else {
		lint.WriteText(os.Stdout, rep)
	}
	if !rep.Passed {
		return 1
	}
	return 0
}
