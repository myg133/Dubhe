package lint

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

var privateKeyRe = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
var awsKeyRe = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
var ghTokenRe = regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`)
var slackTokenRe = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)
var skTokenRe = regexp.MustCompile(`\bsk-[A-Za-z0-9]{20,}\b`)
var jwtRe = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)
var bearerRe = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._\-]{20,}`)
var secretAssignRe = regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|secret[_-]?key|private[_-]?key|client[_-]?secret)\b\s*[:=]\s*["']?([A-Za-z0-9+/=._\-]{8,})`)
var dsnRe = regexp.MustCompile(`(?i)(postgres|postgresql|mysql|redis|mongodb|amqp)://[^\s:@/]+:[^\s@/]+@`)

func isPlaceholderSecret(val string) bool {
	v := strings.ToLower(strings.TrimSpace(val))
	if v == "" {
		return true
	}
	for _, ph := range []string{"example", "placeholder", "changeme", "redacted", "your_", "your-", "inject", "replace", "todo", "dummy", "sample", "not_a", "none", "null", "xxxx"} {
		if strings.Contains(v, ph) {
			return true
		}
	}
	if strings.HasPrefix(v, "<") || strings.HasPrefix(v, "$") || strings.HasPrefix(v, "{{") || strings.HasPrefix(v, "env:") || strings.HasPrefix(v, "vault://") {
		return true
	}
	allSame := true
	for i := 1; i < len(v); i++ {
		if v[i] != v[0] {
			allSame = false
			break
		}
	}
	return allSame
}

func scanTextSecrets(text string) string {
	if privateKeyRe.MatchString(text) {
		return "private key block"
	}
	if awsKeyRe.MatchString(text) {
		return "AWS access key pattern"
	}
	if ghTokenRe.MatchString(text) {
		return "GitHub token pattern"
	}
	if slackTokenRe.MatchString(text) {
		return "Slack token pattern"
	}
	if skTokenRe.MatchString(text) {
		return "API secret key pattern"
	}
	if jwtRe.MatchString(text) {
		return "JWT pattern"
	}
	if bearerRe.MatchString(text) {
		return "Bearer token pattern"
	}
	if m := secretAssignRe.FindStringSubmatch(text); len(m) == 3 && !isPlaceholderSecret(m[2]) {
		return "credential assignment for " + m[1]
	}
	if m := dsnRe.FindStringSubmatch(text); len(m) == 2 {
		without := strings.ReplaceAll(m[0], m[1]+"://", "")
		parts := strings.SplitN(without, "@", 2)
		pw := ""
		if len(parts) == 2 {
			kv := strings.SplitN(parts[0], ":", 2)
			if len(kv) == 2 {
				pw = kv[1]
			}
		}
		if !isPlaceholderSecret(pw) {
			return "DSN with embedded password"
		}
	}
	return ""
}

func skillSectionsPresent(skillMD string) []string {
	text := strings.ToLower(skillMD)
	groups := []struct {
		name string
		kws  []string
	}{
		{"何时使用/适用场景", []string{"何时使用", "适用场景", "使用场景", "when to use"}},
		{"输入", []string{"输入", "input"}},
		{"流程", []string{"流程", "步骤", "procedure", "flow"}},
		{"边界", []string{"边界", "限制", "注意事项", "副作用与回滚", "boundary"}},
	}
	var missing []string
	for _, g := range groups {
		found := false
		for _, kw := range g.kws {
			if strings.Contains(text, kw) {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, g.name)
		}
	}
	return missing
}

func rule11(ctx *evalCtx, p *pkg) RuleOutcome {
	if len(strings.TrimSpace(string(p.SkillMD))) == 0 {
		return failOutcome("SKILL.md is missing or empty", p.relPath(ctx, "SKILL.md"), 0, "add SKILL.md with usage/input/flow/boundary sections")
	}
	if len(p.SkillMD) < 40 || !strings.Contains(string(p.SkillMD), "#") {
		return failOutcome("SKILL.md is too short or lacks markdown headings", p.relPath(ctx, "SKILL.md"), 0, "provide structured SKILL.md")
	}
	if len(p.SkillMD) > 64*1024 {
		return failOutcome("SKILL.md exceeds 64KiB", p.relPath(ctx, "SKILL.md"), 0, "shorten SKILL.md")
	}
	if hasExplicitConfirmationField(p) {
		if missing := skillSectionsPresent(string(p.SkillMD)); len(missing) > 0 {
			return failOutcome("SKILL.md missing required sections: "+strings.Join(missing, ", "), p.relPath(ctx, "SKILL.md"), 0, "add the missing sections")
		}
	}
	if utf8.RuneCountInString(p.Manifest.Summary) > 4000 {
		return failOutcome("manifest summary exceeds 4000 characters", p.relPath(ctx, "manifest.json"), 0, "shorten summary")
	}
	if utf8.RuneCountInString(p.Manifest.Purpose) > 1000 || utf8.RuneCountInString(p.Manifest.Name) > 256 {
		return failOutcome("manifest name/purpose exceeds length bound", p.relPath(ctx, "manifest.json"), 0, "shorten name/purpose")
	}
	if hit := scanTextSecrets(string(p.SkillMD)); hit != "" {
		return failOutcome("SKILL.md contains credential material: "+hit, p.relPath(ctx, "SKILL.md"), 0, "remove secrets from SKILL.md")
	}
	return okOutcome("SKILL.md is readable, bounded and secret-free")
}

func rule12(ctx *evalCtx, p *pkg) RuleOutcome {
	if p.DigestErr != nil {
		return failOutcome("package digest failed: "+p.DigestErr.Error(), p.displayRel(ctx), 0, "fix package files")
	}
	if len(p.Symlinks) > 0 {
		return failOutcome("package contains symlink: "+p.Symlinks[0], p.relPath(ctx, p.Symlinks[0]), 0, "remove symlinks from skill package")
	}
	if len(p.NonRegular) > 0 {
		return failOutcome("package contains non-regular file: "+p.NonRegular[0], p.relPath(ctx, p.NonRegular[0]), 0, "remove non-regular files")
	}
	if len(p.TooLargeFiles) > 0 {
		return failOutcome("file exceeds 4 MiB: "+p.TooLargeFiles[0], p.relPath(ctx, p.TooLargeFiles[0]), 0, "shrink file")
	}
	var total int64
	for _, f := range p.Files {
		total += f.Size
	}
	if total > 8<<20 {
		return failOutcome(fmt.Sprintf("package size %d exceeds 8 MiB", total), p.displayRel(ctx), 0, "shrink package")
	}
	if p.ManifestErr == nil && p.Manifest.ProcedureFile != "" {
		if strings.Contains(p.Manifest.ProcedureFile, "..") || filepath.IsAbs(filepath.FromSlash(p.Manifest.ProcedureFile)) {
			return failOutcome("procedure_file escapes package: "+p.Manifest.ProcedureFile, p.relPath(ctx, "manifest.json"), 0, "set procedure_file inside package")
		}
		if p.ProcedureRel == "" || p.ProcedureErr != nil {
			return failOutcome("procedure_file is missing or unreadable: "+p.Manifest.ProcedureFile, p.relPath(ctx, "manifest.json"), 0, "ensure procedure_file exists inside package")
		}
	}
	if !strings.HasPrefix(p.Digest, "sha256:") {
		return failOutcome("package digest unavailable", p.displayRel(ctx), 0, "fix package files")
	}
	return okOutcome("package files, bounds and digest are valid: " + p.Digest)
}

func rule13(ctx *evalCtx, p *pkg) RuleOutcome {
	for _, f := range p.Files {
		if hit := scanTextSecrets(string(f.Data)); hit != "" {
			return failOutcome("credential pattern in "+f.Rel+": "+hit, p.relPath(ctx, f.Rel), 0, "remove or reference credentials via env/vault placeholders")
		}
	}
	if ctx.Config != nil && ctx.Config.Path != "" {
		if raw, err := os.ReadFile(ctx.Config.Path); err == nil {
			if hit := scanTextSecrets(string(raw)); hit != "" {
				return failOutcome("credential pattern in anchor config: "+hit, ctx.Config.Path, 0, "replace with credential reference placeholders")
			}
		}
	}
	return okOutcome("no credential/secret patterns found")
}

type wasmParseResult struct {
	Imports []string
	Exports map[string]bool
}

func readULEB(data []byte, pos *int) (uint64, error) {
	var result uint64
	var shift uint
	for i := 0; i < 10; i++ {
		if *pos >= len(data) {
			return 0, fmt.Errorf("unexpected EOF in LEB128")
		}
		b := data[*pos]
		*pos = *pos + 1
		result |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return result, nil
		}
		shift += 7
	}
	return 0, fmt.Errorf("LEB128 too long")
}

func readWasmName(data []byte, pos *int) (string, error) {
	n, err := readULEB(data, pos)
	if err != nil {
		return "", err
	}
	if *pos+int(n) > len(data) {
		return "", fmt.Errorf("name length out of range")
	}
	s := string(data[*pos : *pos+int(n)])
	*pos += int(n)
	return s, nil
}

func skipWasmLimits(data []byte, pos *int) error {
	flags, err := readULEB(data, pos)
	if err != nil {
		return err
	}
	if _, err := readULEB(data, pos); err != nil {
		return err
	}
	if flags&0x01 != 0 {
		if _, err := readULEB(data, pos); err != nil {
			return err
		}
	}
	return nil
}

func skipImportDesc(data []byte, pos *int, kind byte) error {
	switch kind {
	case 0x00:
		_, err := readULEB(data, pos)
		return err
	case 0x01:
		if *pos >= len(data) {
			return fmt.Errorf("truncated table import")
		}
		*pos = *pos + 1
		return skipWasmLimits(data, pos)
	case 0x02:
		return skipWasmLimits(data, pos)
	case 0x03:
		if *pos+2 > len(data) {
			return fmt.Errorf("truncated global import")
		}
		*pos += 2
		return nil
	default:
		return fmt.Errorf("unknown import kind %d", kind)
	}
}

func parseWasmImports(data []byte) ([]string, error) {
	pos := 0
	count, err := readULEB(data, &pos)
	if err != nil {
		return nil, err
	}
	var out []string
	for i := uint64(0); i < count; i++ {
		mod, err := readWasmName(data, &pos)
		if err != nil {
			return nil, err
		}
		name, err := readWasmName(data, &pos)
		if err != nil {
			return nil, err
		}
		if pos >= len(data) {
			return nil, fmt.Errorf("truncated import kind")
		}
		kind := data[pos]
		pos++
		if err := skipImportDesc(data, &pos, kind); err != nil {
			return nil, err
		}
		if kind != 0x00 {
			return nil, fmt.Errorf("import kind %d is not allowed", kind)
		}
		if mod != "env" || (name != "log" && name != "now_ms") {
			return nil, fmt.Errorf("import %s.%s is not whitelisted", mod, name)
		}
		out = append(out, mod+"."+name)
	}
	return out, nil
}

func parseWasmExports(data []byte) (map[string]bool, error) {
	pos := 0
	count, err := readULEB(data, &pos)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for i := uint64(0); i < count; i++ {
		name, err := readWasmName(data, &pos)
		if err != nil {
			return nil, err
		}
		if pos >= len(data) {
			return nil, fmt.Errorf("truncated export kind")
		}
		kind := data[pos]
		pos++
		if _, err := readULEB(data, &pos); err != nil {
			return nil, err
		}
		if kind == 0x00 {
			out[name] = true
		}
	}
	return out, nil
}

func parseWasmModule(data []byte) (wasmParseResult, error) {
	res := wasmParseResult{Exports: map[string]bool{}}
	if len(data) < 8 || data[0] != 0x00 || data[1] != 0x61 || data[2] != 0x73 || data[3] != 0x6d {
		return res, fmt.Errorf("not a wasm module")
	}
	if binary.LittleEndian.Uint32(data[4:8]) != 1 {
		return res, fmt.Errorf("unsupported wasm version")
	}
	pos := 8
	for pos < len(data) {
		sectionID := data[pos]
		pos++
		size, err := readULEB(data, &pos)
		if err != nil {
			return res, err
		}
		if pos+int(size) > len(data) {
			return res, fmt.Errorf("section size out of range")
		}
		body := data[pos : pos+int(size)]
		pos += int(size)
		if sectionID == 2 {
			imports, err := parseWasmImports(body)
			if err != nil {
				return res, err
			}
			res.Imports = append(res.Imports, imports...)
		}
		if sectionID == 7 {
			exports, err := parseWasmExports(body)
			if err != nil {
				return res, err
			}
			res.Exports = exports
		}
	}
	return res, nil
}

func findPkgFile(p *pkg, name string) *fileInfo {
	clean := filepath.ToSlash(filepath.Clean(name))
	for i := range p.Files {
		if p.Files[i].Rel == clean {
			return &p.Files[i]
		}
	}
	return nil
}

func scriptDeclarationError(p *pkg) *RuleOutcome {
	if strings.TrimSpace(p.Manifest.ScriptTool) == "" || strings.TrimSpace(p.Manifest.ScriptSideEffect) == "" || strings.TrimSpace(p.Manifest.ScriptSensitivity) == "" {
		out := failOutcome("script tool declaration is incomplete (script_tool/script_side_effect/script_sensitivity)", "", 0, "declare script tool fields explicitly")
		return &out
	}
	if _, ok := sensitivityRank(p.Manifest.ScriptSensitivity); !ok {
		out := failOutcome("script_sensitivity is invalid", "", 0, "use S0..S3")
		return &out
	}
	return nil
}

func checkWasmScript(ctx *evalCtx, p *pkg, scriptFile string) *RuleOutcome {
	f := findPkgFile(p, scriptFile)
	if f == nil {
		out := failOutcome("script_file not found in package: "+scriptFile, p.relPath(ctx, scriptFile), 0, "add the wasm file")
		return &out
	}
	if f.Size == 0 || f.Size > 4<<20 {
		out := failOutcome("script_file size invalid", p.relPath(ctx, scriptFile), 0, "keep wasm <= 4 MiB")
		return &out
	}
	parsed, err := parseWasmModule(f.Data)
	if err != nil {
		out := failOutcome("invalid wasm module: "+err.Error(), p.relPath(ctx, scriptFile), 0, "rebuild wasm with whitelisted host imports")
		return &out
	}
	entry := p.Manifest.ScriptEntrypoint
	if entry == "" {
		entry = "run"
	}
	if !parsed.Exports[entry] {
		out := failOutcome(fmt.Sprintf("entrypoint %q is not exported by wasm module", entry), p.relPath(ctx, scriptFile), 0, "export the configured entrypoint")
		return &out
	}
	return nil
}

func rule15(ctx *evalCtx, p *pkg) RuleOutcome {
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	scriptFile := strings.TrimSpace(p.Manifest.ScriptFile)
	if scriptFile == "" {
		return okOutcome("not applicable: no script_file")
	}
	if !strings.HasSuffix(scriptFile, ".wasm") || strings.Contains(scriptFile, "..") || filepath.IsAbs(filepath.FromSlash(scriptFile)) {
		return failOutcome("script_file must be a package-local .wasm file", p.relPath(ctx, "manifest.json"), 0, "set script_file to scripts/<name>.wasm")
	}
	if failed := checkWasmScript(ctx, p, scriptFile); failed != nil {
		return *failed
	}
	if failed := scriptDeclarationError(p); failed != nil {
		failed.File = p.relPath(ctx, "manifest.json")
		return *failed
	}
	return okOutcome("wasm module, entrypoint and host imports are sandbox-safe")
}

func containsStringFold(list []string, target string) bool {
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), target) {
			return true
		}
	}
	return false
}

func hasWildcard(list []string) bool {
	for _, item := range list {
		if strings.ContainsAny(item, "*?") {
			return true
		}
	}
	return false
}

func desktopSkill(p *pkg) bool {
	for _, tool := range p.Manifest.BoundTools {
		if strings.HasPrefix(tool, "desktop.") {
			return true
		}
	}
	return strings.Contains(strings.ToLower(p.Manifest.System), "desktop")
}

func desktopInputSkill(p *pkg) bool {
	for _, tool := range p.Manifest.BoundTools {
		switch tool {
		case "desktop.mouse_click", "desktop.type_text", "desktop.key_press", "desktop.mouse_drag", "desktop.mouse_scroll", "desktop.window_focus":
			return true
		}
	}
	for _, perm := range p.Manifest.Permissions {
		if strings.HasPrefix(perm, "desktop.input") {
			return true
		}
	}
	return false
}

func skipMaskKey(k string, v any) bool {
	lk := strings.ToLower(k)
	if b, ok := v.(bool); ok && !b {
		if strings.Contains(lk, "mask") || strings.Contains(lk, "redact") || strings.Contains(lk, "crop") {
			return true
		}
	}
	return strings.Contains(lk, "skip_mask") || strings.Contains(lk, "skipmask") || strings.Contains(lk, "unmasked")
}

func scanSkipMask(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, item := range t {
			if skipMaskKey(k, item) {
				return true
			}
			if scanSkipMask(item) {
				return true
			}
		}
	case []any:
		for _, item := range t {
			if scanSkipMask(item) {
				return true
			}
		}
	}
	return false
}

func desktopTerritoryError(ctx *evalCtx, p *pkg) *RuleOutcome {
	hasProcesses := len(p.Manifest.AllowedProcesses) > 0 || (ctx.Config != nil && len(ctx.Config.Desktop.AllowedProcesses) > 0)
	if !hasProcesses {
		out := failOutcome("desktop skill must reference allowed_processes territory", "", 0, "declare allowed_processes in manifest or anchor desktop config")
		return &out
	}
	if hasWildcard(p.Manifest.AllowedProcesses) || hasWildcard(p.Manifest.AllowedRegions) {
		out := failOutcome("desktop skill wildcard process/region is forbidden", "", 0, "use exact process/region entries")
		return &out
	}
	hasRegion := len(p.Manifest.RegionLock) > 0 || (ctx.Config != nil && len(ctx.Config.Desktop.RegionLock) > 0)
	if !hasRegion {
		out := failOutcome("desktop skill must declare region lock", "", 0, "declare region_lock in manifest or anchor desktop config")
		return &out
	}
	if scanSkipMask(p.MapManifest) {
		out := failOutcome("desktop skill must not mark screenshot masking skippable", "", 0, "remove skip-mask flags")
		return &out
	}
	return nil
}

func rule18(ctx *evalCtx, p *pkg) RuleOutcome {
	if !ctx.Opts.WithDesktop {
		return okOutcome("desktop checks not enabled (use --with-desktop)")
	}
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	if !desktopSkill(p) {
		return okOutcome("not a desktop skill")
	}
	if failed := desktopTerritoryError(ctx, p); failed != nil {
		failed.File = p.relPath(ctx, "manifest.json")
		return *failed
	}
	if desktopInputSkill(p) {
		text := strings.ToLower(p.Manifest.SideEffects + " " + p.Manifest.Summary)
		if !strings.Contains(text, "审批") && !strings.Contains(text, "approval") {
			return failOutcome("desktop input skill must declare approval requirement", p.relPath(ctx, "manifest.json"), 0, "state approval requirement in side_effects/summary")
		}
	}
	return okOutcome("desktop territory, region lock and approval declarations present")
}

func rule20(ctx *evalCtx, p *pkg) RuleOutcome {
	if p.DigestErr != nil {
		return failOutcome("package digest unavailable: "+p.DigestErr.Error(), p.displayRel(ctx), 0, "fix package files")
	}
	msg := fmt.Sprintf("linter_version=%s package_digest=%s", LinterVersion, p.Digest)
	storeDir := ctx.Opts.DigestStore
	if storeDir == "" && ctx.Config != nil {
		storeDir = ctx.Config.Skills.StoreDir
	}
	if storeDir != "" && p.Manifest.SkillID != "" && p.Manifest.Version != "" {
		target := filepath.Join(storeDir, p.Manifest.SkillID, p.Manifest.Version)
		if info, err := os.Stat(target); err == nil && info.IsDir() {
			installed := loadPackage(target)
			if installed.DigestErr == nil && installed.Digest != "" && installed.Digest != p.Digest {
				return failOutcome(fmt.Sprintf("immutable version directory changed: installed digest %s differs from package digest %s", installed.Digest, p.Digest), p.displayRel(ctx), 0, "bump version instead of editing an immutable version directory")
			}
			if installed.Digest == p.Digest {
				msg += " immutable_store_digest_match=true"
			}
		}
	}
	return okOutcome(msg)
}
