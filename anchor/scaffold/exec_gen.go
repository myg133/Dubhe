package scaffold

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
)

func restoreGeneratedSource(src string) string {
	return strings.ReplaceAll(src, "{{BT}}", "`")
}

func decodeStrictJSON(raw []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

func readManifestPath(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	full := path
	if info.IsDir() {
		full = joinManifest(path)
		info, err = os.Stat(full)
		if err != nil {
			return nil, err
		}
	}
	if info.Size() > 4<<20 {
		return nil, errors.New("manifest exceeds 4 MiB")
	}
	return os.ReadFile(full)
}

func joinManifest(dir string) string {
	return strings.TrimRight(dir, "/\\") + string(os.PathSeparator) + "manifest.json"
}

func addExecManifestFiles(files map[string][]byte, p *plan) {
	if p.tmpl.ID == "sql" {
		raw := []byte("{\n  \"driver\": \"\",\n  \"dsn_env\": \"\",\n  \"sql_templates\": []\n}\n")
		if p.sqlImport != nil {
			raw = p.sqlImport.Raw
		}
		files["sql_templates/manifest.json"] = raw
	}
	if p.tmpl.ID == "cli" {
		raw := []byte("{\n  \"cli_commands\": []\n}\n")
		if p.cliImport != nil {
			raw = p.cliImport.Raw
		}
		files["cli_commands/manifest.json"] = raw
		if sudoers := cliImportSudoersContent(p); sudoers != "" {
			files["deploy/"+p.opts.ID+".sudoers.example"] = []byte(sudoers)
		}
	}
}

const sqlGlueTemplate = `package anchor

import (
	"os"
	"strings"
)

func (b *Backend) CallSQLTemplate(def ToolDef, args map[string]any) (map[string]any, error) {
	id := strings.TrimPrefix(def.Name, System+".")
	dir := strings.TrimSpace(os.Getenv("AGENTOS_ANCHOR_SQL_TEMPLATES_DIR"))
	if dir == "" {
		dir = "sql_templates"
	}
	exec, err := NewSQLExecutor(dir, b.Policy.SQLTemplates)
	if err != nil {
		return nil, err
	}
	return exec.Execute(id, args)
}
`

const cliGlueTemplate = `package anchor

import (
	"os"
	"strings"
)

func (b *Backend) CallCLICommand(def ToolDef, args map[string]any) (map[string]any, error) {
	id := strings.TrimPrefix(def.Name, System+".")
	dir := strings.TrimSpace(os.Getenv("AGENTOS_ANCHOR_CLI_COMMANDS_DIR"))
	if dir == "" {
		dir = "cli_commands"
	}
	exec, err := NewCLIExecutor(dir, b.Policy.AllowedCommands, b.Policy.AllowedPaths, b.Policy.AllowedCapabilities)
	if err != nil {
		return nil, err
	}
	return exec.Execute(id, args)
}
`
