package osops

import (
	"archive/tar"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

type pacmanLocalPackage struct {
	name    string
	version string
	desc    map[string][]string
}

func parsePacmanDesc(text string) map[string][]string {
	out := map[string][]string{}
	current := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > 2 && strings.HasPrefix(trimmed, "%") && strings.HasSuffix(trimmed, "%") {
			current = strings.ToUpper(strings.Trim(trimmed, "%"))
			continue
		}
		if current == "" {
			continue
		}
		out[current] = append(out[current], trimmed)
	}
	return out
}

func descFirst(fields map[string][]string, key string) string {
	vals := fields[key]
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

func descJoined(fields map[string][]string, key string) string {
	vals := fields[key]
	if len(vals) == 0 {
		return ""
	}
	return strings.Join(vals, " ")
}

func readPacmanLocalPackages(fs FS) ([]pacmanLocalPackage, error) {
	entries, err := fs.ReadDir(PacmanLocal)
	if err != nil {
		return nil, fmt.Errorf("pacman local database unavailable: %w", err)
	}
	out := make([]pacmanLocalPackage, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		raw, err := fs.ReadFile(PacmanLocal + "/" + e.Name() + "/desc")
		if err != nil {
			continue
		}
		fields := parsePacmanDesc(string(raw))
		name := descFirst(fields, "NAME")
		version := descFirst(fields, "VERSION")
		if !ValidPackageName(name) || version == "" {
			continue
		}
		out = append(out, pacmanLocalPackage{name: name, version: version, desc: fields})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

func pacmanInstalledFromFS(fs FS) ([]PacmanPackage, error) {
	pkgs, err := readPacmanLocalPackages(fs)
	if err != nil {
		return nil, err
	}
	out := make([]PacmanPackage, 0, len(pkgs))
	for _, p := range pkgs {
		out = append(out, PacmanPackage{Name: p.name, Version: p.version})
	}
	return out, nil
}

func formatPacmanSize(raw string) string {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n < 0 {
		return ""
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	v := float64(n)
	idx := 0
	for v >= 1024 && idx < len(units)-1 {
		v /= 1024
		idx++
	}
	if idx == 0 {
		return strconv.FormatInt(n, 10) + " B"
	}
	return fmt.Sprintf("%.2f %s", v, units[idx])
}

func formatPacmanDate(raw string) string {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n <= 0 {
		return ""
	}
	return time.Unix(n, 0).Format("Mon 02 Jan 2006 15:04:05 MST")
}

func pacmanInfoMap(fields map[string][]string) map[string]string {
	out := map[string]string{}
	set := func(key, value string) {
		if value == "" || len(out) >= MaxPacmanInfoFields {
			return
		}
		out[key] = TruncateText(value, MaxJournalMessageRunes)
	}
	set("Name", descFirst(fields, "NAME"))
	set("Version", descFirst(fields, "VERSION"))
	set("Description", descFirst(fields, "DESC"))
	set("Architecture", descFirst(fields, "ARCH"))
	set("URL", descFirst(fields, "URL"))
	set("Licenses", descJoined(fields, "LICENSE"))
	set("Groups", descJoined(fields, "GROUPS"))
	set("Provides", descJoined(fields, "PROVIDES"))
	set("Depends On", descJoined(fields, "DEPENDS"))
	set("Required By", descJoined(fields, "REQUIRED_BY"))
	set("Optional For", descJoined(fields, "OPTIONAL_FOR"))
	set("Conflicts With", descJoined(fields, "CONFLICTS"))
	set("Replaces", descJoined(fields, "REPLACES"))
	set("Installed Size", formatPacmanSize(descFirst(fields, "SIZE")))
	set("Packager", descFirst(fields, "PACKAGER"))
	set("Build Date", formatPacmanDate(descFirst(fields, "BUILDDATE")))
	set("Install Date", formatPacmanDate(descFirst(fields, "INSTALLDATE")))
	if reason := descFirst(fields, "REASON"); reason != "" {
		if reason == "1" {
			set("Install Reason", "Explicitly installed")
		} else {
			set("Install Reason", "Installed as a dependency")
		}
	}
	if validation := descJoined(fields, "VALIDATION"); validation != "" {
		if strings.EqualFold(validation, "none") {
			set("Validated By", "None")
		} else {
			set("Validated By", validation)
		}
	}
	return out
}

func pacmanInfoFromFS(fs FS, pkg string) (map[string]string, error) {
	pkgs, err := readPacmanLocalPackages(fs)
	if err != nil {
		return nil, err
	}
	for _, p := range pkgs {
		if p.name == pkg {
			return pacmanInfoMap(p.desc), nil
		}
	}
	return map[string]string{}, nil
}

func pacmanSearchFromFS(fs FS, query string) ([]PacmanPackage, error) {
	pkgs, err := readPacmanLocalPackages(fs)
	if err != nil {
		return nil, err
	}
	needle := strings.ToLower(query)
	out := make([]PacmanPackage, 0)
	for _, p := range pkgs {
		if !strings.Contains(strings.ToLower(p.name), needle) {
			continue
		}
		out = append(out, PacmanPackage{
			Name: p.name, Version: p.version,
			Description: TruncateText(descFirst(p.desc, "DESC"), MaxPacmanDescRunes),
		})
	}
	return out, nil
}

func syncDBReader(raw []byte) io.Reader {
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err == nil {
			return gz
		}
	}
	if len(raw) >= 3 && raw[0] == 'B' && raw[1] == 'Z' && raw[2] == 'h' {
		return bzip2.NewReader(bytes.NewReader(raw))
	}
	return bytes.NewReader(raw)
}

func parseSyncDB(raw []byte) map[string]string {
	out := map[string]string{}
	tr := tar.NewReader(syncDBReader(raw))
	for {
		hdr, err := tr.Next()
		if err != nil {
			break
		}
		if !strings.HasSuffix(hdr.Name, "/desc") && hdr.Name != "desc" {
			continue
		}
		content, err := io.ReadAll(io.LimitReader(tr, 1<<20))
		if err != nil {
			continue
		}
		fields := parsePacmanDesc(string(content))
		name := descFirst(fields, "NAME")
		version := descFirst(fields, "VERSION")
		if !ValidPackageName(name) || version == "" {
			continue
		}
		out[name] = version
	}
	return out
}

func pacmanUpgradesFromFS(fs FS) ([]PacmanUpgrade, error) {
	installed, err := readPacmanLocalPackages(fs)
	if err != nil {
		return nil, err
	}
	syncVersions := map[string]string{}
	entries, err := fs.ReadDir(PacmanSync)
	if err == nil {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".db") {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			raw, err := fs.ReadFile(PacmanSync + "/" + name)
			if err != nil {
				continue
			}
			for pkg, version := range parseSyncDB(raw) {
				syncVersions[pkg] = version
			}
		}
	}
	out := make([]PacmanUpgrade, 0)
	for _, p := range installed {
		avail, ok := syncVersions[p.name]
		if !ok || avail == p.version {
			continue
		}
		out = append(out, PacmanUpgrade{Name: p.name, Current: p.version, Available: avail})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
