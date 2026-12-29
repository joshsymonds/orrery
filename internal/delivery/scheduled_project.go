package delivery

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A project groups linked checkouts for placement and fairness. It carries
// no authority to use another worktree's environment or spend its budget.
func gitProject(host, commonID string) string {
	if host == "" || commonID == "" {
		return ""
	}
	return "git-" + digestOf([]string{host, commonID})
}

func projectOf(e *v1.ProjectEnvironment) string {
	if strings.HasPrefix(e.GetVersion(), "git-") {
		project, _, _ := strings.Cut(e.Version, ".")
		return project
	}
	return gitProject(e.GetHost(), sourceID(e.GetRepository()))
}

// scheduledProjects is a local index for resolving names in Scheduler chat.
// Approved sources have a current pointer. Public host-tools snapshots carry
// the project reported by the source node in their version.
func (c *Controller) scheduledProjects() (map[string]string, error) {
	out := map[string]string{}
	files, err := os.ReadDir(filepath.Join(c.root, "profiles"))
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list scheduled projects: %w", err)
	}
	for _, file := range files {
		name := file.Name()
		var env *v1.ProjectEnvironment
		switch {
		case strings.HasPrefix(name, "source-"):
			env = new(v1.ProjectEnvironment)
			if err := readPrivate(profilePath(c.root, name), env); err != nil {
				return nil, err
			}
			if sourceKey(env) != name {
				continue
			}
		case strings.HasPrefix(name, "git-"):
			p, failure := c.approvedProfile(name)
			if failure != nil {
				return nil, failure
			}
			env = p.Public
		default:
			continue
		}
		if project := projectOf(env); project != "" {
			out[project] = filepath.Dir(env.Repository)
		}
	}
	return out, nil
}
