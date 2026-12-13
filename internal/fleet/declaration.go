// Package fleet defines the private, dormant Warden fleet contracts. It has no
// host, store or engine dependency. No declaration, observation or validation
// result is permission to run work. See docs/fleet.md for the v1 grammar.
package fleet

import fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"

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
