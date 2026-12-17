// Package proof defines the versioned project declaration and proof exchange.
package proof

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/BurntSushi/toml"
	"google.golang.org/protobuf/proto"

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

// Resolve reads the reviewed object and checks its static file dependencies. It never runs discovery.
func Resolve(ctx context.Context, reader DeclarationReader, req ResolveRequest) (*Pin, error) {
	object, data, found, err := reader.ReadProofBlob(ctx, req.Repository, req.Host, req.Base, DeclarationPath)
	if err != nil {
		return nil, fmt.Errorf("read declaration: %w", err)
	}
	if !found {
		if req.Overrides != nil {
			return nil, fmt.Errorf("proofOverrides without a declaration")
		}
		var absent *Pin
		return absent, nil
	}
	pin := &Pin{
		Version:    Version,
		Repository: req.Repository,
		Host:       req.Host,
		Base:       req.Base,
		GitObject:  object,
		SHA256:     fmt.Sprintf("%x", sha256.Sum256(data)),
		Original:   data,
		Authority:  req.Authority,
		Overrides:  proto.CloneOf(req.Overrides),
	}
	pin.Effective, err = pin.resolveDeclaration()
	if err != nil {
		return nil, err
	}
	for _, recipe := range pin.Effective.Recipes {
		for _, input := range recipe.Inputs {
			if input.Path == "" {
				continue
			}
			_, _, exists, readErr := reader.ReadProofBlob(ctx, req.Repository, req.Host, req.Base, input.Path)
			if readErr != nil {
				return nil, fmt.Errorf("input %s: %w", input.Name, readErr)
			}
			if input.Required && !exists {
				return nil, fmt.Errorf("missing required input %s at %s", input.Name, input.Path)
			}
		}
	}
	return pin, nil
}

func (pin *Pin) resolveDeclaration() (Declaration, error) {
	var decl Declaration
	meta, decodeErr := toml.Decode(string(pin.Original), &decl)
	if decodeErr != nil {
		return Declaration{}, fmt.Errorf("decode declaration: %w", decodeErr)
	}
	if unknown := meta.Undecoded(); len(unknown) != 0 {
		return Declaration{}, fmt.Errorf("unknown field %s", unknown[0])
	}
	// TOML keys are case sensitive, but the struct decoder also matches folded names.
	for _, key := range meta.Keys() {
		if key.String() != strings.ToLower(key.String()) {
			return Declaration{}, fmt.Errorf("invalid key %s", key)
		}
	}
	if err := CheckVersion(decl.Version); err != nil {
		return Declaration{}, err
	}
	if err := decl.validate(); err != nil {
		return Declaration{}, err
	}
	if pin.Overrides != nil {
		if err := pin.applyOverrides(&decl); err != nil {
			return Declaration{}, err
		}
		if err := decl.validate(); err != nil {
			return Declaration{}, fmt.Errorf("effective declaration: %w", err)
		}
	}
	return decl, nil
}

type names map[string]bool

func (seen names) add(id string) bool {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(id) != id || seen[id] || strings.ContainsRune(id, 0) {
		return false
	}
	seen[id] = true
	return true
}

func safePath(path string) bool {
	return fs.ValidPath(path) && !strings.ContainsAny(path, "\\:\x00") &&
		!slices.Contains(strings.Split(path, "/"), ".git")
}

func validCommand(argv []string) bool {
	return len(argv) > 0 && strings.TrimSpace(argv[0]) != "" &&
		!slices.ContainsFunc(argv, func(arg string) bool { return strings.ContainsRune(arg, 0) })
}

func (decl Declaration) validate() error {
	if len(decl.Obligations) == 0 {
		return fmt.Errorf("missing obligations")
	}
	recipes := make(map[string]Recipe)
	ids := names{}
	for _, recipe := range decl.Recipes {
		if !ids.add(recipe.ID) {
			return fmt.Errorf("invalid or duplicate recipe %q", recipe.ID)
		}
		if err := recipe.validate(); err != nil {
			return fmt.Errorf("recipe %s: %w", recipe.ID, err)
		}
		recipes[recipe.ID] = recipe
	}
	obligations := names{}
	for _, obligation := range decl.Obligations {
		if !obligations.add(obligation.ID) {
			return fmt.Errorf("invalid or duplicate obligation %q", obligation.ID)
		}
		recipe, ok := recipes[obligation.Recipe]
		if !ok {
			return fmt.Errorf("unknown recipe %q", obligation.Recipe)
		}
		if err := obligation.validate(recipe); err != nil {
			return fmt.Errorf("obligation %s: %w", obligation.ID, err)
		}
	}
	return nil
}

func (recipe Recipe) validate() error {
	if !validCommand(recipe.Argv) || recipe.Directory != "" && !safePath(recipe.Directory) {
		return fmt.Errorf("invalid command or directory")
	}
	if err := validateInputs(recipe.Inputs); err != nil {
		return err
	}
	for _, discovery := range recipe.Discovery {
		if strings.TrimSpace(discovery.Kind) == "" || strings.TrimSpace(discovery.Format) == "" ||
			!validCommand(discovery.Argv) {
			return fmt.Errorf("invalid discovery %q", discovery.Kind)
		}
	}
	return validateMembers(recipe.Members)
}

func validateInputs(list []Input) error {
	inputs := names{}
	for _, input := range list {
		if !inputs.add(input.Name) || strings.TrimSpace(input.Kind) == "" {
			return fmt.Errorf("invalid or duplicate input %q", input.Name)
		}
		if input.Path != "" && (!safePath(input.Path) || input.Path == ".") ||
			input.Required && input.Path == "" && (input.Kind == "source" || input.Kind == "config") {
			return fmt.Errorf("invalid path for input %s", input.Name)
		}
	}
	return nil
}

func validateMembers(members []Member) error {
	ids := names{}
	for _, member := range members {
		if !ids.add(member.ID) || strings.TrimSpace(member.Selector) == "" {
			return fmt.Errorf("invalid or duplicate member %q", member.ID)
		}
		artifacts := names{}
		for _, artifact := range member.Artifacts {
			if !artifacts.add(artifact) || !safePath(artifact) || artifact == "." {
				return fmt.Errorf("invalid or duplicate artifact %q", artifact)
			}
		}
	}
	return nil
}

func (obligation Obligation) validate(recipe Recipe) error {
	phases := names{}
	for _, phase := range obligation.Scope.Phases {
		if !phases.add(phase) {
			return fmt.Errorf("invalid or duplicate phase %q", phase)
		}
	}
	if len(phases) == 0 || len(obligation.Witnesses) == 0 {
		return fmt.Errorf("missing phases or witnesses")
	}
	witnesses := names{}
	for _, witness := range obligation.Witnesses {
		if !witnesses.add(witness.ID) || strings.TrimSpace(witness.Assertion) == "" {
			return fmt.Errorf("invalid or duplicate witness %q", witness.ID)
		}
		index := slices.IndexFunc(recipe.Members, func(member Member) bool { return member.ID == witness.Member })
		if index < 0 || witness.Artifact != "" && !slices.Contains(recipe.Members[index].Artifacts, witness.Artifact) {
			return fmt.Errorf("unknown member or artifact for witness %s", witness.ID)
		}
	}
	return nil
}

func (pin *Pin) applyOverrides(decl *Declaration) error {
	overrides := pin.Overrides
	if err := CheckVersion(overrides.GetVersion()); err != nil {
		return err
	}
	if strings.TrimSpace(pin.Authority) == "" || overrides.GetDeclarationSha256() != pin.SHA256 ||
		len(overrides.GetEntries()) == 0 {
		return fmt.Errorf("proofOverrides need authority, matching declaration SHA-256 and entries")
	}
	seen := names{}
	for _, entry := range overrides.GetEntries() {
		id := entry.GetObligation()
		index := slices.IndexFunc(decl.Obligations, func(obligation Obligation) bool { return obligation.ID == id })
		if index < 0 || !seen.add(id) || strings.TrimSpace(entry.GetReason()) == "" {
			return fmt.Errorf("unknown, duplicate or unexplained override %q", id)
		}
		if err := applyOverride(&decl.Obligations[index], entry); err != nil {
			return fmt.Errorf("override %s: %w", id, err)
		}
	}
	return nil
}

func applyOverride(obligation *Obligation, entry *enginev1.EpicContract_ProofOverrides_Override) error {
	if entry.Recipe == nil && entry.Required == nil && entry.Always == nil && entry.Fresh == nil &&
		entry.AfterRelease == nil {
		return fmt.Errorf("no explicit values")
	}
	scope := &obligation.Scope
	if entry.Required != nil && scope.Required && !entry.GetRequired() {
		return fmt.Errorf("cannot waive required proof")
	}
	if entry.Recipe != nil {
		obligation.Recipe = entry.GetRecipe()
	}
	if entry.Required != nil {
		scope.Required = entry.GetRequired()
	}
	if entry.Always != nil {
		scope.Always = entry.GetAlways()
	}
	if entry.Fresh != nil {
		scope.Fresh = entry.GetFresh()
	}
	if entry.AfterRelease != nil {
		scope.AfterRelease = entry.GetAfterRelease()
	}
	return nil
}

// Keep one private parse for repeated checks of the same reviewed bytes.
// Never publish caller-owned slices or return the cached declaration to callers.
// Overrides depend on the individual pin and always take the full path.
type parsedDeclaration struct {
	source string
	value  Declaration
}

// DeclarationCache retains one immutable parse per proof reader.
type DeclarationCache struct {
	last atomic.Pointer[parsedDeclaration]
}

func (c *DeclarationCache) validationReference(pin *Pin) (Declaration, error) {
	if c == nil || pin.Overrides != nil {
		return pin.resolveDeclaration()
	}
	if last := c.last.Load(); last != nil && last.source == string(pin.Original) {
		return last.value, nil
	}
	value, err := pin.resolveDeclaration()
	if err == nil {
		c.last.Store(&parsedDeclaration{source: string(pin.Original), value: value})
	}
	return value, err
}

// Validate checks the exact reviewed bytes and effective values before insertion, without another Git read.
func (pin *Pin) Validate() error {
	return (*DeclarationCache)(nil).Validate(pin)
}

// Validate checks every pin against its reviewed source. A nil cache disables reuse.
func (c *DeclarationCache) Validate(pin *Pin) error {
	if err := CheckVersion(pin.Version); err != nil {
		return err
	}
	if pin.GitObject == "" || pin.SHA256 != fmt.Sprintf("%x", sha256.Sum256(pin.Original)) ||
		strings.TrimSpace(pin.Authority) == "" {
		return fmt.Errorf("incomplete or mismatched declaration identity")
	}
	effective, err := c.validationReference(pin)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(pin.Effective, effective) {
		return fmt.Errorf("effective proof differs from reviewed declaration and overrides")
	}
	return nil
}
