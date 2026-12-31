package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"agentos/anchor/lint"
	"agentos/anchor/scaffold"
	"agentos/anchor/skillpack"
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
	fmt.Fprintln(os.Stderr, "  anchor new --kind <os|middleware|business> --template <systemd|nonsystemd|redis|pgsql|openapi|sql|cli|ui|blank> --id <id> --system <system> --dept <dept> --out <dir> [--module <go_module>] [--spec <file>] [--base-url <url>] [--aggregate-by-tag] [--response-whitelist] [--sql-templates <dir>] [--cli-commands <dir>] [--port <n>] [--with-desktop] [--with-desktop-input] [--shadow] [--force] [--dry-run] [--json]")
	fmt.Fprintln(os.Stderr, "  anchor template list [--json]")
	fmt.Fprintln(os.Stderr, "  anchor template show <template> [--json]")
	fmt.Fprintln(os.Stderr, "  anchor skill lint <skill_dir> [--strict] [--json] [--with-desktop] [--anchor-config <file>] [--digest-store <dir>]")
	fmt.Fprintln(os.Stderr, "  anchor skill pack <skill_dir> [--out <dir>] (--tier <official|system-owner|shared> --key-file <file> --publisher-id <id> [--trust <file>] | --unsigned) [--reviewer <id> --reviewed-at-ms <n> --review-note <text>] [--created-at-ms <n>] [--previous-version-digest <digest>] [--digest-store <dir>] [--anchor-config <file>] [--with-desktop] [--json]")
	fmt.Fprintln(os.Stderr, "  anchor skill verify <pack_dir|tar.gz> [--trust <file>] [--manifest <file>] [--allow-draft] [--json]")
	fmt.Fprintln(os.Stderr, "  anchor skill keygen --out <key_file> [--json]")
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
	fs.BoolVar(&opts.WithDesktopInput, "with-desktop-input", false, "generate opt-in desktop input tools for the ui template (requires --shadow)")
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
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "anchor skill: expected subcommand lint, pack, verify or keygen")
		return 2
	}
	switch args[0] {
	case "lint":
		return runSkillLint(args[1:])
	case "pack":
		return runSkillPack(args[1:])
	case "verify":
		return runSkillVerify(args[1:])
	case "keygen":
		return runSkillKeygen(args[1:])
	default:
		fmt.Fprintln(os.Stderr, "anchor skill: unknown subcommand", args[0])
		return 2
	}
}

func runSkillLint(args []string) int {
	fs := flag.NewFlagSet("skill lint", flag.ContinueOnError)
	var opts lint.Options
	fs.BoolVar(&opts.Strict, "strict", false, "treat warnings as errors")
	fs.BoolVar(&opts.WithDesktop, "with-desktop", false, "enable desktop territory checks (LINT-18)")
	fs.StringVar(&opts.ConfigPath, "anchor-config", "", "path to touchpoint.json for tool contract checks")
	fs.StringVar(&opts.DigestStore, "digest-store", "", "path to installed skill store for immutable digest check")
	asJSON := fs.Bool("json", false, "print json report")
	flagArgs, positional := splitFlagsAndPositional(args, map[string]bool{"anchor-config": true, "digest-store": true})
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

func printSkillError(prefix string, err error, asJSON bool) int {
	code := skillpack.ErrorCode(err)
	message := err.Error()
	if asJSON {
		raw, _ := json.MarshalIndent(map[string]any{
			"ok":          false,
			"reason_code": code,
			"message":     message,
		}, "", "  ")
		fmt.Println(string(raw))
		return 1
	}
	fmt.Fprintf(os.Stderr, "%s: %s\n", prefix, message)
	return 1
}

func runSkillPack(args []string) int {
	fs := flag.NewFlagSet("skill pack", flag.ContinueOnError)
	var opts skillpack.PackOptions
	fs.StringVar(&opts.OutDir, "out", ".", "output directory for archive and pack-manifest.json")
	fs.StringVar(&opts.Tier, "tier", "", "trust tier: official, system-owner or shared")
	fs.BoolVar(&opts.Unsigned, "unsigned", false, "produce an explicit unsigned draft package")
	fs.StringVar(&opts.KeyFile, "key-file", "", "ed25519 publisher private key file")
	fs.StringVar(&opts.PublisherID, "publisher-id", "", "publisher identity recorded in manifest")
	fs.StringVar(&opts.TrustFile, "trust", "", "local trust store JSON for signer authorization")
	fs.StringVar(&opts.Reviewer, "reviewer", "", "human reviewer for shared tier")
	fs.Int64Var(&opts.ReviewedAtMs, "reviewed-at-ms", 0, "human review timestamp in unix milliseconds for shared tier")
	fs.StringVar(&opts.ReviewNote, "review-note", "", "human review note for shared tier")
	fs.Int64Var(&opts.CreatedAtMs, "created-at-ms", 0, "created_at_ms recorded in manifest (default 0 for reproducibility)")
	fs.StringVar(&opts.PreviousVersionDigest, "previous-version-digest", "", "optional previous version digest")
	fs.StringVar(&opts.DigestStore, "digest-store", "", "installed skill store for immutable version digest check")
	fs.StringVar(&opts.AnchorConfig, "anchor-config", "", "optional touchpoint.json for tool contract lint checks")
	fs.BoolVar(&opts.WithDesktop, "with-desktop", false, "enable desktop territory lint checks")
	asJSON := fs.Bool("json", false, "print json result")
	flagArgs, positional := splitFlagsAndPositional(args, map[string]bool{
		"out": true, "tier": true, "key-file": true, "publisher-id": true, "trust": true,
		"reviewer": true, "reviewed-at-ms": true, "review-note": true, "created-at-ms": true,
		"previous-version-digest": true, "digest-store": true, "anchor-config": true,
	})
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if len(positional) != 1 {
		fmt.Fprintln(os.Stderr, "anchor skill pack: exactly one skill directory required")
		return 2
	}
	opts.SkillDir = positional[0]
	res, err := skillpack.Pack(opts)
	if err != nil {
		return printSkillError("anchor skill pack", err, *asJSON)
	}
	if *asJSON {
		return printJSON(res)
	}
	fmt.Printf("packed %s@%s tier=%s draft=%t package_digest=%s archive=%s manifest=%s\n",
		res.SkillID, res.Version, res.TrustTier, res.Draft, res.PackageDigest, res.ArchivePath, res.ManifestPath)
	return 0
}

func runSkillVerify(args []string) int {
	fs := flag.NewFlagSet("skill verify", flag.ContinueOnError)
	var opts skillpack.VerifyOptions
	fs.StringVar(&opts.TrustFile, "trust", "", "local trust store JSON")
	fs.StringVar(&opts.ManifestPath, "manifest", "", "override pack-manifest.json path")
	fs.BoolVar(&opts.AllowDraft, "allow-draft", false, "allow structural verification of an explicit unsigned draft")
	asJSON := fs.Bool("json", false, "print json result")
	flagArgs, positional := splitFlagsAndPositional(args, map[string]bool{"trust": true, "manifest": true})
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if len(positional) != 1 {
		fmt.Fprintln(os.Stderr, "anchor skill verify: exactly one pack directory or .tar.gz archive required")
		return 2
	}
	opts.Path = positional[0]
	res, err := skillpack.Verify(opts)
	if err != nil {
		if *asJSON {
			if res != nil {
				printJSON(res)
			} else {
				printSkillError("anchor skill verify", err, true)
			}
			return 1
		}
		fmt.Fprintln(os.Stderr, "anchor skill verify:", err)
		return 1
	}
	if !res.OK {
		if *asJSON {
			printJSON(res)
			return 1
		}
		fmt.Println("结构核验通过·未签名草稿·不可信")
		fmt.Printf("draft %s@%s tier=%s mode=%s package_digest=%s archive_verified=%t publisher_id=%s ok=false trusted=false structural_only=true\n",
			res.SkillID, res.Version, res.TrustTier, res.Mode, res.PackageDigest, res.ArchiveVerified, res.PublisherID)
		return 1
	}
	if *asJSON {
		return printJSON(res)
	}
	fmt.Printf("verified %s@%s tier=%s draft=%t mode=%s package_digest=%s archive_verified=%t key_id=%s publisher_id=%s trusted=true\n",
		res.SkillID, res.Version, res.TrustTier, res.Draft, res.Mode, res.PackageDigest, res.ArchiveVerified, res.KeyID, res.PublisherID)
	return 0
}

func runSkillKeygen(args []string) int {
	fs := flag.NewFlagSet("skill keygen", flag.ContinueOnError)
	out := fs.String("out", "", "output ed25519 publisher key file")
	asJSON := fs.Bool("json", false, "print json result")
	flagArgs, positional := splitFlagsAndPositional(args, map[string]bool{"out": true})
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if len(positional) != 0 {
		fmt.Fprintln(os.Stderr, "anchor skill keygen: unexpected positional arguments")
		return 2
	}
	info, err := skillpack.GenerateKeyFile(*out)
	if err != nil {
		return printSkillError("anchor skill keygen", err, *asJSON)
	}
	if *asJSON {
		return printJSON(info)
	}
	fmt.Printf("generated publisher key key_id=%s path=%s public_key=%s\n", info.KeyID, info.Path, info.PublicKey)
	return 0
}
