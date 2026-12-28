// Package transport pins portable Git inputs for durable commands.
package transport

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	privateFile = 0o600
	privateDir  = 0o700
)

var (
	// ErrInvalid means a request is malformed, or its content does not match its declared identity.
	ErrInvalid = errors.New("invalid transport request")
	// ErrDenied means a project or data grant is missing, refused or unreadable. Nothing was transferred under it.
	ErrDenied = errors.New("not granted")
	// ErrUndeclared means the source holds an uncommitted change nobody declared.
	ErrUndeclared = errors.New("undeclared source edit")
	// ErrNonportable means the source needs something its commit does not carry. The work can still run locally.
	ErrNonportable = errors.New("source is not portable")
	// ErrTarget means the host that answered is not the enrolled target: another host, root, boot or platform.
	ErrTarget = errors.New("not the enrolled target")
)

// Target is the enrolled host an attempt is bound to. Root identifies the host's transport directory, so a host rebuilt
// under the same name is another target. Boot binds a start, and not the lookup of an attempt after a reboot.
type Target struct {
	Host     string `json:"host"`
	Root     string `json:"root"`
	Boot     string `json:"boot"`
	Platform string `json:"platform"`
	// Expires ends a transient worker's enrollment. Zero means that it does not expire.
	Expires time.Time `json:"expires,omitzero"`
}

// Edit is one declared change to the committed source. An empty Blob is a deletion.
type Edit struct {
	Path string `json:"path"`
	Blob string `json:"blob"`
	Mode string `json:"mode"`
}

// Source identifies everything that is shipped of a repository. Snapshot makes it and its pack.
type Source struct {
	Comparison string `json:"comparison"`
	Excluded   int64  `json:"excluded"`
	Revision   string `json:"revision"`
	// Base is the revision's tree and Tree the one with the edits applied. The target must realize Tree.
	Base  string `json:"base"`
	Tree  string `json:"tree"`
	Edits []Edit `json:"edits"`
	// Format is the repository's object format, sha1 or sha256.
	Format string `json:"format"`
	// Root is set when the revision has no parents. Any other is shipped as a shallow commit.
	Root bool `json:"root"`
	// Pack is the SHA-256 of the pack and Size its length.
	Pack string `json:"pack"`
	Size int64  `json:"size"`
}

// Preparation is an approved command that makes ignored files in the fresh workspace before the command runs.
type Preparation struct {
	Argv    []string `json:"argv"`
	Outputs []string `json:"outputs"`
}

// Environment is the approved way to make the command's tools on the target.
type Environment struct {
	Activate string `json:"activate"`
	Shell    string `json:"shell"`
	// Inputs maps each approved activation file to its blob ID. A file the activation reads by convention must be here.
	Inputs map[string]string `json:"inputs"`
	// Closure, when set, is the Manifest.Closure the target must realize.
	Closure string        `json:"closure"`
	Prepare []Preparation `json:"prepare"`
}

// Output declares one regular file, by its path in the workspace, that the command leaves for its consumers. An absent
// one makes an otherwise successful attempt Incomplete unless it is Optional.
type Output struct {
	Path     string `json:"path"`
	Optional bool   `json:"optional"`
}

func (s Source) check() error {
	for _, id := range []string{s.Revision, s.Base, s.Tree} {
		if !objectID(id, s.Format) {
			return fmt.Errorf("%w: source needs full object IDs", ErrInvalid)
		}
	}
	if len(s.Pack) != hex.EncodedLen(sha256.Size) || s.Size <= 0 {
		return fmt.Errorf("%w: source pack is not identified", ErrInvalid)
	}
	for _, e := range s.Edits {
		if !localPath(e.Path) ||
			e.Blob != "" && (!objectID(e.Blob, s.Format) || !slices.Contains(fileModes(), e.Mode)) {
			return fmt.Errorf("%w: declared edit %q", ErrInvalid, e.Path)
		}
	}
	return nil
}

// sha1Size is the size of the hash a sha1 repository names its objects by.
const sha1Size = 20

func fileModes() []string { return []string{"100644", "100755", "120000"} }

// objectID accepts only a full object ID, so no name or option can stand in for one.
func objectID(id, format string) bool {
	size := map[string]int{"sha1": hex.EncodedLen(sha1Size), "sha256": hex.EncodedLen(sha256.Size)}[format]
	return size != 0 && len(id) == size && strings.Trim(id, "0123456789abcdef") == ""
}

// localPath accepts a path below the workspace spelled as Git spells it, outside Git's own directory.
func localPath(name string) bool {
	return filepath.IsLocal(name) && filepath.Clean(name) == name && name != "." && !strings.ContainsRune(name, 0) &&
		!slices.ContainsFunc(
			strings.Split(name, "/"),
			func(part string) bool { return strings.EqualFold(part, ".git") },
		)
}
