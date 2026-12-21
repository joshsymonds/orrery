// Package guide serves the planner's static reference from the installed build.
package guide

import (
	"embed"
	"strings"
)

//go:embed *.md
var chapters embed.FS

// Read resolves only the embedded planner parts. A lookup never reads the
// caller's repository, workspace, environment or Change history.
func Read(part string) (string, bool) {
	name, ok := strings.CutPrefix(part, "planner/")
	if !ok || strings.Contains(name, "/") {
		return "", false
	}
	content, err := chapters.ReadFile(name + ".md")
	return string(content), err == nil
}
