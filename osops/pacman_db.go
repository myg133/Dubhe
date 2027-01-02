package osops

import (
	"archive/tar"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"errors"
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

func readPacmanLocalPackages(fs FS, localDir string) ([]pacmanLocalPackage, error) {
	entries, err := fs.ReadDir(localDir)
	if err != nil {
		return nil, fmt.Errorf("pacman local database unavailable: %w", err)
	}
	out := make([]pacmanLocalPackage, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		raw, err := fs.ReadFile(localDir + "/" + e.Name() + "/desc")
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

func pacmanInstalledFromFS(fs FS, localDir string) ([]PacmanPackage, error) {
	pkgs, err := readPacmanLocalPackages(fs, localDir)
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

func pacmanInfoFromFS(fs FS, localDir, pkg string) (map[string]string, error) {
	pkgs, err := readPacmanLocalPackages(fs, localDir)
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

func pacmanSearchFromFS(fs FS, localDir, query string) ([]PacmanPackage, error) {
	pkgs, err := readPacmanLocalPackages(fs, localDir)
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

func detectSyncCompression(raw []byte) string {
	if bytes.HasPrefix(raw, []byte{0x1f, 0x8b}) {
		return "gzip"
	}
	if bytes.HasPrefix(raw, []byte("BZh")) {
		return "bzip2"
	}
	if bytes.HasPrefix(raw, []byte{0x28, 0xb5, 0x2f, 0xfd}) {
		return "zstd"
	}
	if bytes.HasPrefix(raw, []byte{0xfd, 0x37, 0x7a, 0x58, 0x5a, 0x00}) {
		return "xz"
	}
	return ""
}

func syncDBReader(path string, raw []byte) (io.Reader, error) {
	switch detectSyncCompression(raw) {
	case "gzip":
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("sync database gzip invalid %s: %w", path, err)
		}
		return gz, nil
	case "bzip2":
		return bzip2.NewReader(bytes.NewReader(raw)), nil
	case "zstd", "xz":
		return nil, fmt.Errorf("sync database compression unsupported: %s (%s)", path, detectSyncCompression(raw))
	default:
		return bytes.NewReader(raw), nil
	}
}

func parseSyncDB(path string, raw []byte) (map[string]string, error) {
	reader, err := syncDBReader(path, raw)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	tr := tar.NewReader(reader)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("sync database parse failed %s: %w", path, err)
		}
		if !strings.HasSuffix(hdr.Name, "/desc") && hdr.Name != "desc" {
			continue
		}
		content, err := io.ReadAll(io.LimitReader(tr, 1<<20))
		if err != nil {
			return nil, fmt.Errorf("sync database entry unreadable %s: %w", path, err)
		}
		fields := parsePacmanDesc(string(content))
		name := descFirst(fields, "NAME")
		version := descFirst(fields, "VERSION")
		if !ValidPackageName(name) || version == "" {
			continue
		}
		out[name] = version
	}
	return out, nil
}

func pacmanUpgradesFromFS(fs FS, localDir, syncDir string) ([]PacmanUpgrade, error) {
	installed, err := readPacmanLocalPackages(fs, localDir)
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(syncDir)
	if err != nil {
		return nil, fmt.Errorf("pacman sync database unavailable: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".db") {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return nil, errors.New("pacman sync database unavailable: no .db files")
	}
	sort.Strings(names)
	syncVersions := map[string]string{}
	for _, name := range names {
		raw, err := fs.ReadFile(syncDir + "/" + name)
		if err != nil {
			return nil, fmt.Errorf("pacman sync database unreadable %s: %w", name, err)
		}
		parsed, err := parseSyncDB(name, raw)
		if err != nil {
			return nil, err
		}
		for pkg, version := range parsed {
			syncVersions[pkg] = version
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
