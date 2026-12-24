// Package artifacts turns an accepted Candidate into one verified set of bytes and carries those bytes unchanged to
// each destination store. Accepted bytes are retrieved once from trusted storage. When only the source exists, every
// request for the same Input shares one durable build.
//
// The package decides no authority. Its caller establishes acceptance, permits a retry and chooses destinations. The
// caller also supplies persistence through Ledger and execution through Commands, so the local command service is
// enough and nothing here depends on a scheduler.
package artifacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	// ErrMissing reports that a store does not hold the content.
	ErrMissing = errors.New("artifacts: content is missing")
	// ErrMismatch reports content or an identity that differs from the one pinned.
	ErrMismatch = errors.New("artifacts: does not match the pinned identity")
	// ErrStale reports a request about a revision, digest or build that is no longer the one decided on.
	ErrStale = errors.New("artifacts: stale request")
	// ErrNotReady reports that no verified artifact is established yet.
	ErrNotReady = errors.New("artifacts: no verified artifact yet")
)

// Input pins everything that selects one output. Two requests with equal Inputs share one build.
type Input struct {
	// Revision is the full ID of the source commit.
	Revision string `json:"revision"`
	// Configuration is the project's name for this output.
	Configuration string `json:"configuration"`
	// Build is the project's shell command, run by sh -ec at the top of a clean checkout.
	Build string `json:"build"`
	// Output is the regular file the build leaves, relative to the checkout. A symlink to one is followed.
	Output string `json:"output"`
	// Environment is the version of the approved project environment. It is empty for plain host tools.
	Environment string `json:"environment"`
	// Platform is GOOS/GOARCH of the host that builds.
	Platform string `json:"platform"`
}

// Key is the identity under which requests coalesce. It is safe as a file name and as an operation ID.
func (i Input) Key() (string, error) {
	data, err := json.Marshal(i)
	if err != nil {
		return "", fmt.Errorf("artifacts: encode input: %w", err)
	}
	sum := sha256.Sum256(data)
	return "v1-" + hex.EncodeToString(sum[:]), nil
}

func (i Input) validate() error {
	if !regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`).MatchString(i.Revision) {
		return fmt.Errorf("artifacts: revision %q is not a full commit ID", i.Revision)
	}
	if i.Configuration == "" || strings.TrimSpace(i.Build) == "" || i.Platform == "" {
		return errors.New("artifacts: name the configuration, its build command and its platform")
	}
	if !filepath.IsLocal(i.Output) || path.Clean(i.Output) != i.Output || i.Output == "." {
		return fmt.Errorf("artifacts: output %q is not a clean path inside the checkout", i.Output)
	}
	return nil
}

// Blob names exact content.
type Blob struct {
	// Digest is "sha256:" and the hex SHA-256 of the content.
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

func (b Blob) validate() error {
	if !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(b.Digest) || b.Size < 0 {
		return fmt.Errorf("artifacts: %q with size %d does not identify content", b.Digest, b.Size)
	}
	return nil
}

// Artifact is exact content with the input that produced it and the records that establish it.
type Artifact struct {
	Blob

	Input Input `json:"input"`
	// Tree is the source tree the build host observed. It is empty for bytes built elsewhere.
	Tree string `json:"tree,omitempty"`
	// Evidence names the records that establish the content, such as a build's Observation.
	Evidence []string `json:"evidence,omitempty"`
}

// Acceptance identifies the accepted Candidate a request relies on. The caller has established it.
type Acceptance struct {
	Candidate string   `json:"candidate"`
	Revision  string   `json:"revision"`
	Evidence  []string `json:"evidence,omitempty"`
}

// Request asks for the artifact of one Input on behalf of one consumer.
type Request struct {
	// Consumer identifies who is waiting, such as a Release and configuration. Repeating a request is a replay.
	Consumer string
	// Repository is the absolute path of a checkout that has the revision.
	Repository string
	Input      Input
	Acceptance Acceptance
	// Artifact is the accepted artifact, when one exists. Without it the source is built.
	Artifact *Artifact
	// Timeout bounds the build from the moment it is decided. Zero sets no limit. The first request decides it.
	Timeout time.Duration
}

func (r Request) validate() error {
	if err := r.Input.validate(); err != nil {
		return err
	}
	if r.Consumer == "" || r.Acceptance.Candidate == "" || !filepath.IsAbs(r.Repository) || r.Timeout < 0 {
		return errors.New("artifacts: name the consumer, the accepted Candidate and the repository's absolute path")
	}
	if r.Acceptance.Revision != r.Input.Revision {
		return fmt.Errorf("%w: Candidate %s was accepted at %s, not %s",
			ErrStale, r.Acceptance.Candidate, r.Acceptance.Revision, r.Input.Revision)
	}
	if r.Artifact == nil {
		return nil
	}
	if r.Artifact.Input != r.Input {
		return fmt.Errorf("%w: the accepted artifact came from a different input", ErrMismatch)
	}
	return r.Artifact.validate()
}

// Ledger keeps one Record per key across restarts.
type Ledger interface {
	// Update applies change to the Record stored under key, or to a zero Record when there is none, and commits the
	// result before it returns. Updates of one key are serialized across every process that shares the Ledger. An
	// error from change is returned as it is and commits nothing. change has no other effect and can run again, each time
	// on a Record that nothing else holds.
	Update(ctx context.Context, key string, change func(*Record) error) error
}

// Commands is the durable command service.
type Commands interface {
	// Submit commits the command under its ID and returns. Submitting an ID again starts nothing.
	Submit(ctx context.Context, c Command) error
	// Inspect reports what is known of a command. An ID never submitted is CommandUnknown.
	Inspect(ctx context.Context, id string) (Outcome, error)
}

// Command is one build to run in a clean checkout of Revision.
type Command struct {
	ID          string
	Repository  string
	Revision    string
	Environment string
	Platform    string
	Argv        []string
	// Deadline is in Unix milliseconds. Zero is no limit. It does not move when the command is submitted again.
	Deadline int64
}

// CommandState is how far a command got.
type CommandState string

// A command is lost when its end was not seen. It may have had effects.
const (
	CommandUnknown CommandState = "unknown"
	CommandRunning CommandState = "running"
	CommandExited  CommandState = "exited"
	CommandLost    CommandState = "lost"
)

// Outcome is what the command host observed. Everything but State counts only once the command has exited or is lost.
type Outcome struct {
	State    CommandState
	ExitCode int32
	// Revision, Environment and Platform are what the command really ran on.
	Revision, Tree, Environment, Platform string
	// Evidence is the ID of the retained result. Detail explains it briefly.
	Evidence, Detail string
}

// Source is trusted storage.
type Source interface {
	// Open returns the content named by digest, or an error that matches ErrMissing.
	Open(ctx context.Context, digest string) (io.ReadCloser, error)
}

// Destination is the artifact store of one destination. It receives bytes and offers no way to run anything there.
type Destination interface {
	// Verify reads the stored content back. It returns nil only when that is exactly blob, and otherwise an error
	// that matches ErrMissing or ErrMismatch, or one that says the content could not be read.
	Verify(ctx context.Context, blob Blob) error
	// Receive stores blob from content. An error leaves the outcome to Verify.
	Receive(ctx context.Context, blob Blob, content io.Reader) error
}
