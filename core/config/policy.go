package config

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var errContentOutOfScope = errors.New("content_policy_out_of_scope")

var placeholderPattern = regexp.MustCompile(`\{\{\s*[\w.]+\s*\}\}`)

var credentialPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token|api[ _-]?key|access[ _-]?key|secret[ _-]?key|private[ _-]?key|auth[ _-]?key|credential|access[ _-]?token|refresh[ _-]?token|id[ _-]?token)\b\s*(?:[=:：]|\bis\b)\s*\S+`),
	regexp.MustCompile(`(?:密码|口令|令牌|密钥|私钥|凭据)\s*(?:[:：=]|是|为)\s*\S+`),
	regexp.MustCompile(`(?i)-----begin [a-z0-9 ]+-----`),
	regexp.MustCompile(`(?i)\bssh-(rsa|ed25519|ecdsa|dss)\b`),
	regexp.MustCompile(`(?i)aaaab3nza`),
	regexp.MustCompile(`(?i)\bbearer\s+[a-z0-9._-]+`),
	regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^/\s:@]+:[^/\s@]+@`),
	regexp.MustCompile(`(?i)[?&](?:access[_-]?token|refresh[_-]?token|id[_-]?token|token|api[_-]?key|apikey|secret|password|passwd)=[^&\s]+`),
	regexp.MustCompile(`(?i)\beyj[a-z0-9_-]*\.[a-z0-9_-]+\.[a-z0-9_-]+`),
	regexp.MustCompile(`(?i)\bghp_[a-z0-9]{16,}`),
	regexp.MustCompile(`(?i)\bgithub_pat_[a-z0-9_]{16,}`),
	regexp.MustCompile(`(?i)\bsk-(proj-)?[a-z0-9_-]{16,}`),
	regexp.MustCompile(`(?i)\bsk_(live|test)_[a-z0-9]{16,}`),
	regexp.MustCompile(`(?i)\bxox[baprs]-[a-z0-9-]{10,}`),
	regexp.MustCompile(`(?i)\baiza[a-z0-9_-]{20,}`),
	regexp.MustCompile(`(?i)\b(akia|asia)[0-9a-z]{16}\b`),
	regexp.MustCompile(`(?i)\bglpat-[a-z0-9_-]{16,}`),
}

var memoryScopeMarkers = []string{
	"operation_flow", "operation flow", "操作流程", "操作步骤", "流程步骤", "操作办法", "处理办法",
	"procedure", "tool_call", "tool call", "tools/call",
	"调用序列", "工具调用", "tool schema", "input_schema", "参数模板",
	"credential", "凭证", "凭据", "口令", "password", "passwd", "密码", "api key", "api_key", "apikey",
	"secret", "secret_key", "密钥", "private key", "私钥", "公钥", "ssh-key", "ssh key",
	"access_key", "access key", "bearer", "token=",
	"然后", "最后", "接着", "首先",
	"手册", "运行手册",
}

const commandToken = `(?:bash|sh|zsh|dash|ksh|fish|pwsh|powershell|python[0-9.]*|perl|ruby|php|terraform|tofu|ansible-playbook|ansible|helm|helmfile|kubectl|docker|podman|docker-compose|openssl|gpg|base64)`

var memoryScopePatterns = []*regexp.Regexp{
	regexp.MustCompile(`\bstep\s*[0-9]+`),
	regexp.MustCompile(`第\s*[一二三四五六七八九十0-9]+\s*步`),
	regexp.MustCompile(`步骤\s*[0-9一二三四五六七八九十]+\s*[:：]`),
	regexp.MustCompile(`先\s*[a-z_][a-z0-9_.-]*\s*(?:再|然后|最后|接着)\s*[a-z_][a-z0-9_.-]*`),
	regexp.MustCompile(`先.*(?:再|然后).*(?:最后|接着)`),
	regexp.MustCompile(`(?i)\bhow\s+to\b`),
	regexp.MustCompile(`(?i)\b(?:sop|playbook|runbook)\b`),
	regexp.MustCompile(`(?i)\b(?:first|second|third|final)\s+step\b`),
	regexp.MustCompile(`(^|[^0-9a-z])[0-9]{1,2}\s*[。、)）、．]\s*[a-z\p{Han}]`),
	regexp.MustCompile(`(^|[^0-9])[0-9]{1,2}\s*\.\s*[a-z\p{Han}]`),
	regexp.MustCompile(`(^|[\s（(。；;，,])(?:[一二三四五六七八九十]{1,3})\s*[、.．)）]\s*[a-z\p{Han}]`),
	regexp.MustCompile(`[①-⑳⓪-⓿❶-❿]`),
	regexp.MustCompile(`[a-z_][a-z0-9_]*\.[a-z_][a-z0-9_]*\(`),
	regexp.MustCompile(`->|=>|→|⇒|➜|➔`),
	regexp.MustCompile(`调用\s+[a-z_][a-z0-9_.]*`),
	regexp.MustCompile(`(^|\s)(cmd|command)\s*:`),
	regexp.MustCompile(`命令\s*[:：]`),
	regexp.MustCompile(`命令\s+[a-z_][a-z0-9_.]*`),
	regexp.MustCompile(`(执行|运行)\s*[:：]?\s*[` + "`" + `'"]?(?:` + commandToken + `|[a-z_][a-z0-9_]*\.[a-z0-9_.-]+)`),
	regexp.MustCompile(`\b(?:run|execute|invoke)\b\s*[:：]\s*[` + "`" + `'"]?[a-z_][a-z0-9_.-]*`),
	regexp.MustCompile(`\b(?:run|execute|invoke)\b\s+[` + "`" + `'"]?[a-z_][a-z0-9_]*\.[a-z0-9_.-]+`),
	regexp.MustCompile(`\b(?:run|execute|invoke)\b\s*[` + "`" + `'"][^` + "`" + `'"]+[` + "`" + `'"]`),
	regexp.MustCompile(`\btool\s*[:：]\s*[a-z_][a-z0-9_.]*`),
	regexp.MustCompile(`(?i)(^|[\s;|&(` + "`" + `])(?:bash|sh|zsh|dash|ksh|fish|pwsh|powershell|python[0-9.]*|node|perl|ruby|php)\s+-[a-z]*c\b`),
	regexp.MustCompile(`(?i)(^|[\s;|&(` + "`" + `])sudo\s+[^\s]`),
	regexp.MustCompile(`(?i)(^|[\s;|&(` + "`" + `])ssh\s+[^\s]`),
	regexp.MustCompile(`(?i)(^|[\s;|&(` + "`" + `])(?:rm|chmod|chown|dd|mkfs)\s+-[a-z]`),
	regexp.MustCompile(`(?i)(^|[\s;|&(` + "`" + `])(?:curl|wget)\s+[^\s]`),
	regexp.MustCompile(`(?i)\bterraform\s+(?:apply|destroy|import|taint|untaint|state|plan)\b`),
	regexp.MustCompile(`(?i)\bansible-playbook\s+[^\s]`),
	regexp.MustCompile(`(?i)\bhelm\s+(?:upgrade|install|uninstall|rollback|delete)\b`),
	regexp.MustCompile(`(?i)\bkubectl\s+(?:delete|apply|create|replace|patch|edit|exec|run|scale|drain|cordon|uncordon|rollout|attach|cp|set|taint)\b`),
	regexp.MustCompile(`(?i)(^|[\s;|&(` + "`" + `])(?:docker|podman)\s+(?:container\s+)?(?:stop|start|run|exec|rm|rmi|kill|pull|push|build|restart)\b`),
	regexp.MustCompile(`(?i)\|\s*(?:sh|bash|zsh|dash|ksh|fish|python[0-9.]*|perl|ruby|php|node|tee|nc|curl|wget|sudo|rm)\b`),
	regexp.MustCompile(`(^|\s)\d?>{1,2}\s*(?:/|~/|\./|\.\./|\$)`),
	regexp.MustCompile(`(^|\s)<\s*(?:/|~/|\./|\.\./)`),
	regexp.MustCompile(`(^|\s)(?:&&|\|\|)\s*[a-z]`),
	regexp.MustCompile("\\$\\(|`[^`]+`"),
	regexp.MustCompile(`(?i)(^|[\s;|&(` + "`" + `])(?:cat|ls|cp|mv|mkdir|touch|tee|sed|awk|grep|find|tar|zip|unzip|head|tail|sort|uniq|wc|cut|tr|echo|printf|whoami|uname|ps|top|df|du|free|netstat|ss|lsof|ip|ifconfig|route|ping|dig|nslookup|host)\s+(?:-|/|\./|\.\./|~|\$|["'` + "`" + `]|[^\s]*[/.]\S*)`),
}

var sequentialThen = regexp.MustCompile(`\bthen\b`)

var latinEnumeration = regexp.MustCompile(`(^|\s)[A-Z]\s*[.、．)）]\s*[A-Za-z\p{Han}]`)

func collapseSpacedLetters(space string) string {
	tokens := strings.Split(space, " ")
	out := make([]string, 0, len(tokens))
	run := []string{}
	flush := func() {
		if len(run) == 0 {
			return
		}
		out = append(out, strings.Join(run, ""))
		run = run[:0]
	}
	for _, tok := range tokens {
		core := tok
		suffix := ""
		if strings.HasSuffix(core, ":") {
			suffix = ":"
			core = strings.TrimSuffix(core, ":")
		} else if strings.HasSuffix(core, "：") {
			suffix = "："
			core = strings.TrimSuffix(core, "：")
		}
		if len(core) == 1 && core[0] >= 'a' && core[0] <= 'z' {
			run = append(run, core)
			if suffix != "" {
				run[len(run)-1] += suffix
				flush()
			}
			continue
		}
		flush()
		out = append(out, tok)
	}
	flush()
	return strings.Join(out, " ")
}

func cleanFormatChars(v string) string {
	var b strings.Builder
	for _, r := range v {
		if unicode.Is(unicode.Cf, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func compactContent(v string) string {
	var b strings.Builder
	for _, r := range v {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func normalizePolicyText(v string) (string, string, string, string, string, string) {
	cleaned := cleanFormatChars(v)
	orig := strings.ToLower(cleaned)
	nfkc := norm.NFKC.String(cleaned)
	raw := strings.ToLower(nfkc)
	space := strings.Join(strings.Fields(raw), " ")
	caseSpace := strings.Join(strings.Fields(nfkc), " ")
	return orig, raw, space, collapseSpacedLetters(space), compactContent(space), caseSpace
}

func stripAndThen(v string) string {
	return strings.ReplaceAll(v, " and then ", " ")
}

func markerCompactEligible(marker string) bool {
	return !strings.ContainsAny(marker, "=:：")
}

func matchPatterns(patterns []*regexp.Regexp, variants []string) bool {
	for _, pattern := range patterns {
		for _, v := range variants {
			if pattern.MatchString(v) {
				return true
			}
		}
	}
	return false
}

func ValidateCredential(field string) error {
	orig, raw, space, collapsed, compact, _ := normalizePolicyText(field)
	if strings.TrimSpace(space) == "" {
		return nil
	}
	if matchPatterns(credentialPatterns, []string{space, raw, orig, collapsed, compact}) {
		return fmt.Errorf("credential policy forbids secret or credential content")
	}
	return nil
}

func ValidateMemoryScope(field string) error {
	orig, raw, space, collapsed, compact, caseSpace := normalizePolicyText(field)
	if strings.TrimSpace(space) == "" {
		return nil
	}
	variants := []string{space, raw, orig, collapsed}
	if matchPatterns(credentialPatterns, append(append([]string(nil), variants...), compact)) {
		return fmt.Errorf("semantic memory forbids operation, tool call or credential content")
	}
	for _, marker := range memoryScopeMarkers {
		m := strings.ToLower(strings.TrimSpace(norm.NFKC.String(marker)))
		if m == "" {
			continue
		}
		for _, v := range variants {
			if strings.Contains(v, m) {
				return fmt.Errorf("semantic memory forbids %q content", marker)
			}
		}
		if markerCompactEligible(marker) {
			mc := compactContent(m)
			if mc != "" && strings.Contains(compact, mc) {
				return fmt.Errorf("semantic memory forbids %q content", marker)
			}
		}
	}
	all := append(append([]string(nil), variants...), compact)
	if matchPatterns(memoryScopePatterns, all) {
		return fmt.Errorf("semantic memory forbids operation, tool call or credential content")
	}
	if latinEnumeration.MatchString(caseSpace) {
		return fmt.Errorf("semantic memory forbids operation, tool call or credential content")
	}
	for _, v := range []string{orig, raw, space, collapsed} {
		if sequentialThen.MatchString(stripAndThen(v)) {
			return fmt.Errorf("semantic memory forbids operation, tool call or credential content")
		}
	}
	return nil
}

func ValidateIntentTemplate(tpl string) error {
	if strings.TrimSpace(tpl) == "" {
		return nil
	}
	rendered := placeholderPattern.ReplaceAllString(tpl, "alpha")
	return ValidateCredential(rendered)
}
