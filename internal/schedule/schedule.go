package schedule

import (
	"cmp"
	"slices"
	"strings"
)

// The statuses of a schedule.
const (
	Scheduled = "scheduled"
	Paused    = "paused"
	Completed = "completed"
	Cancelled = "cancelled"
)

// Selection is where and with what a conversation runs. Dir is empty for the project's own directory.
type Selection struct {
	Host    string `json:"host,omitempty"`
	Dir     string `json:"dir,omitempty"`
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
}

// State is what a schedule stores beside its project, due time and run count.
type State struct {
	Title        string    `json:"title"`
	Prompt       string    `json:"prompt"`
	Timing       Timing    `json:"timing"`
	Status       string    `json:"status"`
	Creator      string    `json:"creator,omitempty"`
	Inherited    Selection `json:"inherited"`
	Overrides    Selection `json:"overrides"`
	Problem      string    `json:"problem,omitempty"`
	ProblemSince int64     `json:"problemSince,omitempty"`
	Updated      int64     `json:"updated"`
}

// Effective returns the inherited selection with the overrides applied, for a project in projectDir. The inherited model
// belongs to the inherited harness, and the inherited effort to both, so neither outlives an override of what it is for.
func (s State) Effective(projectDir string) Selection {
	model, effort := s.Inherited.Model, s.Inherited.Effort
	harness := cmp.Or(s.Overrides.Harness, s.Inherited.Harness)
	if harness != s.Inherited.Harness {
		model, effort = "", ""
	}
	if s.Overrides.Model != "" {
		model, effort = s.Overrides.Model, ""
	}
	return Selection{
		Host:    cmp.Or(s.Overrides.Host, s.Inherited.Host),
		Dir:     cmp.Or(s.Overrides.Dir, projectDir),
		Harness: harness, Model: model, Effort: effort,
	}
}

// ProjectDir returns the project that dir belongs to, as projectOf of web/src/tree.ts groups conversations: a directory
// under `<repo>.worktrees/<name>` or `<repo>-worktrees/<name>` belongs to `<repo>`.
func ProjectDir(dir string) string {
	parts := slices.DeleteFunc(strings.Split(dir, "/"), func(part string) bool { return part == "" })
	const home = 2
	kept := 0
	if len(parts) >= home && (parts[0] == "home" || parts[0] == "Users") {
		kept = home
	}
	folders := slices.Clone(parts[:kept])
	for i := kept; i < len(parts); i++ {
		repo := parts[i]
		if i+1 < len(parts) {
			for _, suffix := range []string{".worktrees", "-worktrees"} {
				if base, ok := strings.CutSuffix(parts[i], suffix); ok && base != "" {
					repo = base
					i++
					break
				}
			}
		}
		folders = append(folders, repo)
	}
	return "/" + strings.Join(folders, "/")
}
