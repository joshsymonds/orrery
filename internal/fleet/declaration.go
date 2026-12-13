// Package fleet defines the private, dormant Warden fleet contracts. No declaration,
// observation or validation result is permission to run work. See docs/fleet.md for the v1 grammar.
package fleet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"math"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Version and the only paths from which v1 declarations may be resolved.
const (
	Version         = 1
	DeclarationPath = ".orrery/fleet.toml"
	InstalledRef    = "refs/orrery/fleet/warden-fleet"
)

// Parser rejects unknown keys (including project assertions of authority),
// unsupported versions and ambiguous or inconsistent profiles.
type Parser interface {
	Parse(data []byte) (Declaration, error)
}

// Declaration indexes independently selectable profiles by unique name.
type Declaration struct {
	Version  uint32             `toml:"version"`
	Profiles map[string]Profile `toml:"profiles"`
}

// Profile describes one literal invocation. Normal and strict invocations use
// separate profiles. Routes are alternatives, capabilities are conjunctive.
type Profile struct {
	Argv         []string     `toml:"argv"`
	Tree         string       `toml:"tree"`
	Base         Base         `toml:"base"`
	Edits        []string     `toml:"edits"`
	Toolchain    Toolchain    `toml:"toolchain"`
	Inputs       Inputs       `toml:"inputs"`
	Outputs      Outputs      `toml:"outputs"`
	Routes       []Route      `toml:"routes"`
	Locality     Locality     `toml:"locality"`
	Capabilities Capabilities `toml:"capabilities"`
	Exclusive    Exclusive    `toml:"exclusive"`
	Minimum      Dimensions   `toml:"minimum"`
	Estimate     Dimensions   `toml:"estimate"`
}

// Base determines whether the pinned tree may carry an explicit delta.
type Base string

// BaseCommit is pristine; BaseEdited accepts only the allowlisted paths.
const (
	BaseCommit Base = "commit"
	BaseEdited Base = "edited"
)

// Toolchain names a locked environment and entry, not an installation script.
type Toolchain struct {
	Lock       string `toml:"lock"`
	LockSHA256 string `toml:"lock_sha256"`
	Entry      string `toml:"entry"`
	Cache      Cache  `toml:"cache"`
}

// Cache is the permitted sharing boundary for build state.
type Cache string

// CacheAttempt isolates every try. CacheProject never crosses projects or lock identities.
const (
	CacheAttempt Cache = "attempt"
	CacheProject Cache = "project"
)

// Inputs separates transferable paths from those confined to the authorized origin.
type Inputs struct {
	Portable  []string `toml:"portable"`
	SiteBound []string `toml:"site_bound"`
}

// Outputs bounds all artifacts together. Dumps also require their own permission.
type Outputs struct {
	Paths    []string `toml:"paths"`
	MaxBytes int64    `toml:"max_bytes"`
	Return   Delivery `toml:"return"`
	Dump     Delivery `toml:"dump"`
}

// Delivery bounds how far an artifact may travel.
type Delivery string

// DeliveryDeny forbids collection; DeliveryLocal confines it to the producing site.
const (
	DeliveryDeny   Delivery = "deny"
	DeliveryLocal  Delivery = "local"
	DeliveryReturn Delivery = "return"
)

// Route selects a symbolic path to a class. It cannot create reach.
type Route struct {
	Class string `toml:"class"`
	Name  string `toml:"name"`
}

// Locality narrows the set of eligible destinations.
type Locality string

// LocalityPortable still requires private reach. LocalityOrigin permits no relocation.
const (
	LocalityPortable Locality = "portable"
	LocalityOrigin   Locality = "origin"
)

// Capabilities names required platform, tool and device properties, not install commands.
type Capabilities struct {
	Platform string   `toml:"platform"`
	Tools    []string `toml:"tools"`
	GPU      string   `toml:"gpu"`
	ICD      string   `toml:"icd"`
	Fork     string   `toml:"fork"`
	Heap     HeapKind `toml:"heap"`
}

// HeapKind distinguishes private device memory from a heap backed by system RAM.
type HeapKind string

// HeapDedicated and HeapShared describe observed heaps; HeapEither is a requirement only.
const (
	HeapDedicated HeapKind = "dedicated"
	HeapShared    HeapKind = "shared"
	HeapEither    HeapKind = "either"
)

// Exclusive names the scopes that cannot overlap another holder.
type Exclusive struct {
	Host      bool     `toml:"host"`
	Device    bool     `toml:"device"`
	Resources []string `toml:"resources"`
}

// Dimensions uses pointers for independently optional, nonnegative amounts.
// VRAM is per eligible device, never the sum across devices.
type Dimensions struct {
	CPUCores  *float64 `toml:"cpu_cores"`
	RAMBytes  *int64   `toml:"ram_bytes"`
	GPUCount  *int64   `toml:"gpu_count"`
	VRAMBytes *int64   `toml:"vram_bytes"`
}

// Wire preserves presence. Clone the values so a later estimate correction
// cannot change a request that already owns its original dimensions.
func (d Dimensions) Wire() *fleetv1.FleetDimensions {
	return &fleetv1.FleetDimensions{
		CpuCores: copyAmount(d.CPUCores), RamBytes: copyAmount(d.RAMBytes),
		GpuCount: copyAmount(d.GPUCount), VramBytes: copyAmount(d.VRAMBytes),
	}
}

func copyAmount[T int64 | float64](amount *T) *T {
	if amount == nil {
		return nil
	}
	value := *amount
	return &value
}

// TOMLParser inspects even an uninstalled draft. It cannot produce trusted pins.
type TOMLParser struct{}

// Parse deliberately omits TOML errors (which can contain arbitrary source lines).
func (TOMLParser) Parse(data []byte) (Declaration, error) {
	var doc Declaration
	meta, decodeErr := toml.NewDecoder(bytes.NewReader(data)).Decode(&doc)
	if decodeErr != nil {
		return Declaration{}, errors.New("invalid fleet TOML or field type")
	}
	for _, key := range meta.Undecoded() {
		if len(key) > 3 && key[2] == "capabilities" {
			return Declaration{}, errors.New("unknown capability field; project authority is not accepted")
		}
	}
	if len(meta.Undecoded()) != 0 || !exactKeys(meta) {
		return Declaration{}, errors.New("unknown fleet field; project authority is not accepted")
	}
	if doc.Version != Version {
		return Declaration{}, errors.New("missing or incompatible fleet version")
	}
	if len(doc.Profiles) == 0 {
		return Declaration{}, errors.New("missing fleet profiles")
	}
	for name, profile := range doc.Profiles {
		if !symbol(name) || !requiredFields(meta, name, profile) {
			return Declaration{}, errors.New("invalid profile name or missing required field")
		}
		if err := validateProfile(profile); err != nil {
			return Declaration{}, err
		}
	}
	if err := consistentProfiles(doc.Profiles); err != nil {
		return Declaration{}, err
	}
	if !protectedPaths(doc.Profiles) {
		return Declaration{}, errors.New("profile paths overlap a site-bound input or protected lock")
	}
	return doc, nil
}

// The decoder also matches struct tags by case folding. Only the profile name
// is a map key; every field tag is lower-case ASCII.
func exactKeys(meta toml.MetaData) bool {
	for _, key := range meta.Keys() {
		for i, part := range key {
			if i != 1 && strings.Trim(part, "abcdefghijklmnopqrstuvwxyz_0123456789") != "" {
				return false
			}
		}
	}
	return true
}

// The remaining required fields have invalid zero values.
func requiredFields(meta toml.MetaData, name string, profile Profile) bool {
	const profiles = "profiles"
	caps := profile.Capabilities
	for key, value := range map[string]string{"gpu": caps.GPU, "icd": caps.ICD, "fork": caps.Fork, "heap": string(caps.Heap)} {
		if meta.IsDefined(profiles, name, "capabilities", key) && value == "" {
			return false
		}
	}
	return profile.Edits != nil && profile.Inputs.Portable != nil && profile.Inputs.SiteBound != nil &&
		profile.Outputs.Paths != nil && caps.Tools != nil && profile.Exclusive.Resources != nil &&
		meta.IsDefined(profiles, name, "exclusive", "host") && meta.IsDefined(profiles, name, "exclusive", "device") &&
		meta.IsDefined(profiles, name, "outputs", "max_bytes") &&
		(!meta.IsDefined(profiles, name, "toolchain", "lock_sha256") || validDigest(profile.Toolchain.LockSHA256))
}

func consistentProfiles(profiles map[string]Profile) error {
	commands := make(map[string]bool)
	locks := make(map[string]string)
	digests := make(map[string]string)
	for _, profile := range profiles {
		command := strings.Join(profile.Argv, "\x00")
		if commands[command] {
			return errors.New("ambiguous literal command")
		}
		commands[command] = true
		tool := profile.Toolchain
		lock := path.Join(profile.Tree, tool.Lock)
		if previous := locks[tool.Entry]; previous != "" && previous != lock {
			return errors.New("conflicting locks for toolchain entry")
		}
		locks[tool.Entry] = lock
		if tool.LockSHA256 != "" {
			if previous := digests[lock]; previous != "" && previous != tool.LockSHA256 {
				return errors.New("conflicting toolchain lock digests")
			}
			digests[lock] = tool.LockSHA256
		}
	}
	return nil
}

// A second invocation cannot turn a site-bound input into portable data or
// make another invocation's lock writable. Compare in repository coordinates.
func protectedPaths(profiles map[string]Profile) bool {
	var private, writable, exported []string
	locks := make([]string, 0, len(profiles))
	for _, profile := range profiles {
		full := func(name string) string { return strings.ToLower(path.Join(profile.Tree, name)) }
		locks = append(locks, full(profile.Toolchain.Lock))
		for _, name := range profile.Inputs.SiteBound {
			private = append(private, full(name))
		}
		for _, name := range slices.Concat(profile.Edits, profile.Outputs.Paths) {
			writable = append(writable, full(name))
		}
		for _, name := range profile.Inputs.Portable {
			exported = append(exported, full(name))
		}
		if profile.Locality == LocalityPortable {
			exported = append(exported, full("."))
		}
	}
	return !pathConflict(private, slices.Concat(exported, writable, locks)) && !pathConflict(locks, writable)
}

func pathConflict(protected, other []string) bool {
	for _, name := range protected {
		for _, candidate := range other {
			if candidate == "." || strings.HasPrefix(name+"/", candidate+"/") ||
				strings.HasPrefix(candidate+"/", name+"/") {
				return true
			}
		}
	}
	return false
}

func validateProfile(profile Profile) error {
	if !literal(profile.Argv) {
		return errors.New("invalid literal command")
	}
	if !profile.Minimum.valid() || !profile.Estimate.valid() {
		return errors.New("invalid minimum or estimate")
	}
	if !validRequirements(profile) {
		return errors.New("invalid capability, exclusivity or route")
	}
	tool := profile.Toolchain
	if !symbol(tool.Entry) || (tool.Cache != CacheAttempt && tool.Cache != CacheProject) {
		return errors.New("invalid toolchain entry or cache")
	}
	if !validDelivery(profile) {
		return errors.New("invalid output or locality policy")
	}
	if !validPaths(profile) {
		return errors.New("unsafe or overlapping tree, lock, edits, inputs or outputs")
	}
	return nil
}

func validDigest(value string) bool {
	_, err := hex.DecodeString(value)
	return err == nil && len(value) == sha256.Size*2 && strings.ToLower(value) == value
}

func literal(argv []string) bool {
	return len(argv) != 0 && strings.TrimSpace(argv[0]) != "" && !slices.ContainsFunc(argv, func(arg string) bool {
		return strings.ContainsRune(arg, 0) || !utf8.ValidString(arg)
	})
}

func symbol(value string) bool {
	return value != "" && strings.Trim(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == ""
}

func distinctSymbols(names []string) bool {
	seen := make(map[string]bool)
	for _, name := range names {
		if seen[name] || !symbol(name) {
			return false
		}
		seen[name] = true
	}
	return true
}

func validRequirements(profile Profile) bool {
	caps := profile.Capabilities
	if !symbol(caps.Platform) || !distinctSymbols(caps.Tools) || !distinctSymbols(profile.Exclusive.Resources) {
		return false
	}
	for _, feature := range []string{caps.GPU, caps.ICD, caps.Fork} {
		if feature != "" && !symbol(feature) {
			return false
		}
	}
	if !slices.Contains([]HeapKind{"", HeapDedicated, HeapShared, HeapEither}, caps.Heap) {
		return false
	}
	seen := make(map[Route]bool)
	for _, route := range profile.Routes {
		if seen[route] || !symbol(route.Class) || !symbol(route.Name) {
			return false
		}
		seen[route] = true
	}
	return len(seen) != 0
}

func (d Dimensions) valid() bool {
	if cpu := d.CPUCores; cpu != nil && (*cpu < 0 || math.IsNaN(*cpu) || math.IsInf(*cpu, 0)) {
		return false
	}
	for _, count := range []*int64{d.RAMBytes, d.GPUCount, d.VRAMBytes} {
		if count != nil && *count < 0 {
			return false
		}
	}
	return true
}

func validDelivery(profile Profile) bool {
	if profile.Locality != LocalityPortable && profile.Locality != LocalityOrigin {
		return false
	}
	out := profile.Outputs
	levels := []Delivery{DeliveryDeny, DeliveryLocal, DeliveryReturn}
	dump := slices.Index(levels, out.Dump)
	if out.MaxBytes < 0 || dump < 0 || dump > slices.Index(levels, out.Return) {
		return false
	}
	return len(profile.Inputs.SiteBound) == 0 || (profile.Locality == LocalityOrigin && out.Return != DeliveryReturn)
}

func canonicalPath(name string) bool {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, `\:*?[]{}~`) ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, ".git") || strings.TrimRight(part, ". ") != part {
			return false
		}
	}
	return true
}

func validPaths(profile Profile) bool {
	if profile.Tree != "." && !canonicalPath(profile.Tree) {
		return false
	}
	pristine := profile.Base == BaseCommit && len(profile.Edits) == 0
	edited := profile.Base == BaseEdited && len(profile.Edits) > 0
	if !pristine && !edited {
		return false
	}
	paths := slices.Concat(profile.Edits, profile.Inputs.Portable, profile.Inputs.SiteBound, profile.Outputs.Paths,
		[]string{profile.Toolchain.Lock})
	seen := map[string]bool{DeclarationPath: true}
	for _, name := range paths {
		full := strings.ToLower(path.Join(profile.Tree, name))
		if !canonicalPath(name) || seen[full] {
			return false
		}
		seen[full] = true
	}
	for name := range seen {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if seen[parent] {
				return false
			}
		}
	}
	return true
}
