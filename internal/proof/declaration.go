// Package proof defines the versioned project declaration and proof exchange.
package proof

import (
	"context"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// DeclarationPath is relative to the root tree of the reviewed Git commit.
const DeclarationPath = ".orrery/proofs.toml"

// Declaration is the project-owned file, before execution-contract overrides.
type Declaration struct {
	Version     uint32       `toml:"version"     json:"version"`
	Recipes     []Recipe     `toml:"recipes"     json:"recipes"`
	Obligations []Obligation `toml:"obligations" json:"obligations"`
}

// Recipe describes a reproducible invocation, not a judgment of its output.
type Recipe struct {
	ID        string      `toml:"id"        json:"id"`
	Argv      []string    `toml:"argv"      json:"argv"`
	Directory string      `toml:"directory" json:"directory"`
	Inputs    []Input     `toml:"inputs"    json:"inputs"`
	Discovery []Discovery `toml:"discovery" json:"discovery"`
	Members   []Member    `toml:"members"   json:"members"`
}

// Input names a source, selection basis, dependency, toolchain, config or external input.
type Input struct {
	Kind     string `toml:"kind"     json:"kind"`
	Name     string `toml:"name"     json:"name"`
	Path     string `toml:"path"     json:"path"`
	Required bool   `toml:"required" json:"required"`
}

// Discovery obtains resolved inputs or dependency edges for the manifest.
type Discovery struct {
	Kind     string   `toml:"kind"     json:"kind"`
	Argv     []string `toml:"argv"     json:"argv"`
	Format   string   `toml:"format"   json:"format"`
	Required bool     `toml:"required" json:"required"`
}

// Member identifies one observable part of a batch.
type Member struct {
	ID        string   `toml:"id"        json:"id"`
	Selector  string   `toml:"selector"  json:"selector"`
	Artifacts []string `toml:"artifacts" json:"artifacts"`
}

// Obligation is local to the declaration, not a canonical Requirement id.
type Obligation struct {
	ID        string    `toml:"id"        json:"id"`
	Recipe    string    `toml:"recipe"    json:"recipe"`
	Scope     Scope     `toml:"scope"     json:"scope"`
	Witnesses []Witness `toml:"witnesses" json:"witnesses"`
}

// Scope keeps policy dimensions independent, including when proof is due.
type Scope struct {
	Required     bool     `toml:"required"      json:"required"`
	Always       bool     `toml:"always"        json:"always"`
	Fresh        bool     `toml:"fresh"         json:"fresh"`
	AfterRelease bool     `toml:"after_release" json:"afterRelease"`
	Phases       []string `toml:"phases"        json:"phases"`
}

// Witness is expected even if the corresponding member never appears.
type Witness struct {
	ID        string `toml:"id"        json:"id"`
	Member    string `toml:"member"    json:"member"`
	Artifact  string `toml:"artifact"  json:"artifact"`
	Assertion string `toml:"assertion" json:"assertion"`
}

// Overrides preserves field presence, including an explicit false.
type Overrides = enginev1.EpicContract_ProofOverrides

// Pin retains the bytes actually reviewed, independently of the effective values.
type Pin struct {
	Version    uint32      `json:"version"`
	Repository string      `json:"repository"`
	Host       string      `json:"host"`
	Base       string      `json:"base"`
	GitObject  string      `json:"gitObject"`
	SHA256     string      `json:"sha256"`
	Original   []byte      `json:"original"`
	Overrides  *Overrides  `json:"overrides,omitempty"`
	Authority  string      `json:"authority"`
	Effective  Declaration `json:"effective"`
}

// ResolveRequest is supplied by trusted preparation, never a proof reader.
type ResolveRequest struct {
	Repository string
	Host       string
	Base       string
	Overrides  *Overrides
	Authority  string
}

// DeclarationReader reads a regular blob by repository, host, full commit and relative path.
// Only an absent path returns found=false without an error.
type DeclarationReader interface {
	ReadProofBlob(
		ctx context.Context,
		repository, host, commit, path string,
	) (object string, data []byte, found bool, err error)
}

// Resolver is the preparation seam. A nil pin without error means no opt-in.
type Resolver func(context.Context, DeclarationReader, ResolveRequest) (*Pin, error)

// Resolve refuses to prepare proof work until the Git resolver is installed.
func Resolve(context.Context, DeclarationReader, ResolveRequest) (*Pin, error) {
	return nil, ErrUnavailable
}
