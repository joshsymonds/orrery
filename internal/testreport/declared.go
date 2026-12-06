package testreport

import (
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Declaration is how a gate's test report is declared in the project file: the format the report is in, and the path
// the gate's command writes it to, relative to the gate's workspace.
type Declaration struct {
	Format string
	Path   string
}

// sectionReports is the top-level table of a project file that declares each gate's test report. internal/pools and
// internal/gates leave it alone, so it passes their key checks.
const sectionReports = "reports"

// keyFormat and keyPath are the keys a [reports.NAME] table holds.
const (
	keyFormat = "format"
	keyPath   = "path"
)

var reportNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// reportFile is one [reports.NAME] table as the file spells it. Whether a key is present is read from the metadata,
// since a zero value cannot tell a missing key from one set to empty.
type reportFile struct {
	Format string `toml:"format"`
	Path   string `toml:"path"`
}

type reportDocument struct {
	Reports map[string]reportFile `toml:"reports"`
}

// Declared returns the report declarations in data, the content of the project file at path, keyed by gate name. It
// reads the [reports.<gate>] tables, each with a format and a path, and leaves every key outside [reports] to its
// readers. It returns an error naming path and the key when a table is malformed: an unknown key under a report, a
// missing or unknown format, a missing, absolute or workspace-escaping path, or a gate name that does not match
// [a-z][a-z0-9_]*. A file with no [reports] table gives an empty map.
func Declared(path string, data []byte) (map[string]Declaration, error) {
	var doc reportDocument
	md, err := toml.Decode(string(data), &doc)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err = checkReportKeys(md); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	out := make(map[string]Declaration, len(doc.Reports))
	for _, name := range slices.Sorted(maps.Keys(doc.Reports)) {
		decl, reportErr := checkReport(md, name, doc.Reports[name])
		if reportErr != nil {
			return nil, fmt.Errorf("%s: %w", path, reportErr)
		}
		out[name] = decl
	}
	return out, nil
}

// checkReportKeys refuses a gate name that does not match the pattern, and any key under [reports] that a report
// does not define. Keys outside [reports] pass.
func checkReportKeys(md toml.MetaData) error {
	for _, key := range md.Keys() {
		if len(key) == 0 || key[0] != sectionReports {
			continue
		}
		switch {
		case len(key) == 1, len(key) == 2 && reportNamePattern.MatchString(key[1]):
		case len(key) == 2 && !reportNamePattern.MatchString(key[1]):
			return fmt.Errorf("reports.%s: gate name must match [a-z][a-z0-9_]*", key[1])
		case len(key) == 3 && (key[2] == keyFormat || key[2] == keyPath):
		default:
			return fmt.Errorf("unknown key %s", key)
		}
	}
	return nil
}

// checkReport checks one gate's report table and returns its declaration.
func checkReport(md toml.MetaData, name string, raw reportFile) (Declaration, error) {
	for _, key := range []string{keyFormat, keyPath} {
		if !md.IsDefined(sectionReports, name, key) {
			return Declaration{}, fmt.Errorf("reports.%s.%s: missing key", name, key)
		}
	}
	switch raw.Format {
	case FormatGoTestJSON, FormatJUnit:
	default:
		return Declaration{}, fmt.Errorf("reports.%s.format: unknown format %q, want %q or %q",
			name, raw.Format, FormatGoTestJSON, FormatJUnit)
	}
	if err := checkReportPath(name, raw.Path); err != nil {
		return Declaration{}, err
	}
	return Declaration(raw), nil
}

// checkReportPath refuses an empty path, an absolute one, and one that leaves the gate's workspace.
func checkReportPath(name, path string) error {
	if path == "" {
		return fmt.Errorf("reports.%s.path: path is empty", name)
	}
	if filepath.IsAbs(path) {
		return fmt.Errorf("reports.%s.path: %q is absolute, want a path relative to the gate's workspace", name, path)
	}
	clean := filepath.Clean(path)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("reports.%s.path: %q leaves the gate's workspace", name, path)
	}
	return nil
}
