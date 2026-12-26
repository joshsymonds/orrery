// Package rollout publishes one frozen Release to destinations on this machine, stage by stage, and verifies what runs
// there before it goes further.
//
// An Engine keeps nothing of its own. Its whole record is a State, which the controller persists through Hooks.Save and
// hands back after a restart. The controller also decides, freshly for each effect, whether it may happen, through
// Hooks.Permit. A State says what was published and whether it was healthy. It never says that a Design is fulfilled.
package rollout

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/joshsymonds/orrery/internal/delivery/publication"
)

// LocalExecutable is the publisher that replaces one executable file on this machine in one step.
const LocalExecutable = "local-executable"

// Plan is one Release as it was frozen. Nothing in it changes once a rollout has started.
type Plan struct {
	// Release identifies the publication for every Design it serves. Receipt identities derive from it.
	Release  string   `json:"release"`
	Artifact Artifact `json:"artifact"`
	// Stages are published in order. Each must be verified before the next one begins.
	Stages []Stage `json:"stages"`
}

// Artifact is the accepted executable, by content.
type Artifact struct {
	// Digest is "sha256:" and the hex SHA-256 of the executable.
	Digest string `json:"digest"`
	// Tracked names the executable in a commit. Without it Hooks.Retrieve supplies the bytes.
	Tracked *Tracked `json:"tracked,omitempty"`
	// Key is the caller's own name for the record that established the bytes. The Engine only keeps it.
	Key string `json:"key,omitempty"`
}

// Tracked is an executable that Git records in one commit.
type Tracked struct {
	Repository string `json:"repository"`
	Revision   string `json:"revision"`
	Path       string `json:"path"`
}

// Stage is a set of destinations that are published and verified together.
type Stage struct {
	Name         string        `json:"name"`
	Destinations []Destination `json:"destinations"`
}

// Destination is one place the Release goes to, with everything its publication does and needs.
type Destination struct {
	ID string `json:"id"`
	// Publisher names what a publication does here. Only LocalExecutable is defined.
	Publisher string `json:"publisher"`
	// Path is the absolute path of the file, free of symlinks.
	Path string `json:"path"`
	// Expect is what Path must hold before the publication: a digest, or publication.Absent. It is empty when Path could
	// not be read, and the first look that reaches it then establishes what is replaced.
	Expect string `json:"expect"`
	// Approvals are what Hooks.Permit must confirm for each effect here.
	Approvals []string `json:"approvals"`
	// Optional lets the rollout go on while this destination is offline. Any other destination is required.
	Optional bool `json:"optional,omitempty"`
	// Activate is a command that makes the running process take up the new file, such as a service restart. It must
	// hand the process to a supervisor: what the command leaves running itself is stopped.
	Activate []string     `json:"activate,omitempty"`
	Verify   Verification `json:"verify"`
	// Rollback says how the previous executable is restored. Without it no rollback can be requested here.
	Rollback *Restoration `json:"rollback,omitempty"`
	// Exposes names what can take up the content held here without this rollout, while it is published here.
	Exposes []Exposure `json:"exposes,omitempty"`
}

// Exposure is a resource that can pick up what a destination holds outside the rollout's own steps, such as a machine
// that installs whatever a shared pin names. A Resource that is the ID of a destination ends when that has the content.
type Exposure struct {
	Resource string `json:"resource"`
	// How is the ordinary operation that would do it.
	How string `json:"how"`
}

// Restoration is the separate authority and verification of a rollback.
type Restoration struct {
	Approvals []string     `json:"approvals"`
	Verify    Verification `json:"verify"`
}

// Verification establishes what runs at a destination and whether it is healthy.
type Verification struct {
	Running Running `json:"running"`
	Checks  []Check `json:"checks"`
	// DeadlineSeconds bounds the verification from its start, across restarts.
	DeadlineSeconds int64 `json:"deadlineSeconds"`
	// RetrySeconds is how long to wait before looking again while the deadline allows. Zero allows one look.
	RetrySeconds int64 `json:"retrySeconds,omitempty"`
}

// Running says how to identify the software in use. Exactly one field is set.
type Running struct {
	// PIDFile holds the process ID of a compiled program started from Path.
	PIDFile string `json:"pidFile,omitempty"`
	// Command runs Path itself and must exit with zero, for a program that does not stay running.
	Command []string `json:"command,omitempty"`
}

// Check is one health criterion. A nonzero exit fails it. A command that cannot finish, or that prints nothing where
// Expect asks for something, leaves it unknown.
type Check struct {
	Name string   `json:"name"`
	Argv []string `json:"argv"`
	// Expect is text the output must contain.
	Expect string `json:"expect,omitempty"`
}

// Validate refuses a plan that leaves an effect, its authority or its success undefined.
func (p Plan) Validate() error {
	if p.Release == "" || len(p.Stages) == 0 {
		return errors.New("rollout: name the release and at least one stage")
	}
	if !publication.ValidDigest(p.Artifact.Digest) {
		return fmt.Errorf("rollout: artifact digest %q is not a sha256 digest", p.Artifact.Digest)
	}
	ids, paths := map[string]bool{}, map[string]bool{}
	for _, stage := range p.Stages {
		if stage.Name == "" || len(stage.Destinations) == 0 {
			return errors.New("rollout: name each stage and its destinations")
		}
		for _, d := range stage.Destinations {
			if d.ID == "" || ids[d.ID] || paths[d.Path] {
				return fmt.Errorf("rollout: destination %q at %s needs its own id and path", d.ID, d.Path)
			}
			ids[d.ID], paths[d.Path] = true, true
			if err := d.validate(); err != nil {
				return fmt.Errorf("rollout: destination %s: %w", d.ID, err)
			}
		}
	}
	return nil
}

func (d Destination) validate() error {
	if d.Publisher != LocalExecutable {
		return fmt.Errorf("publisher %q is undefined, use %q", d.Publisher, LocalExecutable)
	}
	if !cleanPath(d.Path) {
		return fmt.Errorf("path %q is not a clean absolute path", d.Path)
	}
	if d.Expect != "" && d.Expect != publication.Absent && !publication.ValidDigest(d.Expect) {
		return fmt.Errorf("expected state %q is neither a digest nor %q", d.Expect, publication.Absent)
	}
	if !named(d.Approvals) {
		return errors.New("name the approvals its publication needs")
	}
	if slices.ContainsFunc(d.Exposes, func(e Exposure) bool { return e.Resource == "" || e.How == "" }) {
		return errors.New("name each resource it exposes and how that picks the content up")
	}
	if len(d.Activate) > 0 && (d.Activate[0] == "" || d.Verify.Running.PIDFile == "") {
		return errors.New("an activation needs a command and a pidFile that identifies the process it affects")
	}
	if err := d.Verify.validate(d.Path); err != nil {
		return err
	}
	return d.validateRollback()
}

func (d Destination) validateRollback() error {
	if d.Rollback == nil {
		return nil
	}
	if !named(d.Rollback.Approvals) {
		return errors.New("name the approvals its rollback needs")
	}
	if len(d.Activate) > 0 && d.Rollback.Verify.Running.PIDFile == "" {
		return errors.New("a rollback that activates needs a pidFile too")
	}
	if err := d.Rollback.Verify.validate(d.Path); err != nil {
		return fmt.Errorf("rollback: %w", err)
	}
	return nil
}

func (v Verification) validate(path string) error {
	if v.DeadlineSeconds <= 0 || v.RetrySeconds < 0 {
		return errors.New("give the verification a deadline in seconds")
	}
	if (v.Running.PIDFile == "") == (len(v.Running.Command) == 0) {
		return errors.New("identify the running software by either a pidFile or a command")
	}
	if v.Running.PIDFile != "" && !cleanPath(v.Running.PIDFile) {
		return fmt.Errorf("pidFile %q is not a clean absolute path", v.Running.PIDFile)
	}
	if len(v.Running.Command) > 0 && v.Running.Command[0] != path {
		return fmt.Errorf("the identifying command must run %s itself", path)
	}
	if len(v.Checks) == 0 {
		return errors.New("name at least one health check")
	}
	names := map[string]bool{}
	for _, check := range v.Checks {
		if check.Name == "" || names[check.Name] || len(check.Argv) == 0 || check.Argv[0] == "" {
			return fmt.Errorf("health check %q needs its own name and a command", check.Name)
		}
		names[check.Name] = true
	}
	return nil
}

func cleanPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path
}

func named(approvals []string) bool {
	return len(approvals) > 0 && !slices.Contains(approvals, "")
}
