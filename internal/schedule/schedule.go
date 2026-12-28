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

// Selection is where and with what a conversation runs. Dir is empty for the project's own directory. An inherited Dir is
// the folder of a creator that runs outside its project's directory, and belongs to the inherited host.
type Selection struct {
	Host    string `json:"host,omitempty"`
	Dir     string `json:"dir,omitempty"`
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
}

// State is what a schedule stores beside its project, due time and run count.
type State struct {
	Title   string `json:"title"`
	Prompt  string `json:"prompt"`
	Timing  Timing `json:"timing"`
	Status  string `json:"status"`
	Creator string `json:"creator,omitempty"`
	// Checkout keeps a page selection distinct from the shared worktree permission scope.
	Checkout string `json:"checkout,omitempty"`
	// DefaultHost records why the inherited host was chosen, even when it equals the project host.
	DefaultHost  bool      `json:"defaultHost,omitempty"`
	Inherited    Selection `json:"inherited"`
	Overrides    Selection `json:"overrides"`
	Problem      string    `json:"problem,omitempty"`
	ProblemSince int64     `json:"problemSince,omitempty"`
	// Notice names the owner's notice about Problem. It keeps the title of the time it was sent.
	Notice string `json:"notice,omitempty"`
	// Bounded reports that the page chose where the runs execute, so each run is admitted as a start from the page is.
	Bounded bool  `json:"bounded,omitempty"`
	Updated int64 `json:"updated"`
}

// Effective returns the inherited selection with the overrides applied, for a project in projectDir. The inherited model
// belongs to the inherited harness, the inherited effort to both, and an inherited directory to the inherited host, so none
// outlives an override of what it is for.
func (s State) Effective(projectDir string) Selection {
	model, effort := s.Inherited.Model, s.Inherited.Effort
	harness := cmp.Or(s.Overrides.Harness, s.Inherited.Harness)
	if harness != s.Inherited.Harness {
		model, effort = "", ""
	}
	if s.Overrides.Model != "" {
		model, effort = s.Overrides.Model, ""
	}
	host, dir := cmp.Or(s.Overrides.Host, s.Inherited.Host), s.Inherited.Dir
	if host != s.Inherited.Host {
		dir = ""
	}
	return Selection{
		Host:    host,
		Dir:     cmp.Or(s.Overrides.Dir, dir, s.Checkout, projectDir),
		Harness: harness, Model: model, Effort: effort,
	}
}

// WithoutProblem returns s with nothing holding the due run up.
func (s State) WithoutProblem() State {
	s.Problem, s.ProblemSince, s.Notice = "", 0, ""
	return s
}

// ProjectDir proposes the legacy project path for a worktree name. The host
// must verify the worktree before using this path for schedule access.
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
