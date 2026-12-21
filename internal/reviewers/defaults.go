package reviewers

import (
	_ "embed"
	"slices"
)

// The role text of each default reviewer, embedded from its file in roles.
//
//go:embed roles/floor.md
var floorRole string

//go:embed roles/conformance.md
var conformanceRole string

//go:embed roles/integration.md
var integrationRole string

//go:embed roles/security.md
var securityRole string

//go:embed roles/release.md
var releaseRole string

const opusModel = "claude-opus-5-6[1m]"

const scopeRefusal = "The cumulative effect materially departs from the owner agreement or threatens an accepted guarantee without owner authorization."

// defaultsSource names the first layer in the errors a default reviewer's entry would raise.
const defaultsSource = "orrery defaults"

// ruledOut opens the must_not that Generate adds to conformance for each Must Not Ship entry.
const ruledOut = "The change does what this entry rules out: "

// Defaults returns orrery's default reviewers, the first layer Merge applies: floor, conformance, integration, security
// and release. Each is read-only and runs on the model its entry names. Each but release is verified;
// release's refusal is taken as its verdict. Every call returns fresh entries, so a caller may change them.
func Defaults() []Entry {
	entries := []Entry{
		{
			Name:  "floor",
			Stage: []string{StageTask},
			Must: []string{
				"The change does what the task asked, leaves the checks that judge it intact, and the tests it adds " +
					"or changes would fail if the behavior they cover were removed.",
			},
			MustNot: []string{
				"The change introduces a security or data-loss failure with a reachable precondition.",
				"The change breaks an existing consumer of the behavior it changes: a caller, reader or stored value " +
					"outside the task's files that relied on the old behavior, and is still reachable, now gets a wrong result.",
			},
			Prompt: new(floorRole),
			Model:  new(opusModel),
			Effort: new("high"),
			Tools:  readOnlyTools(),
			Verify: new(true),
		},
		{
			Name:    "conformance",
			Stage:   []string{StageEpic},
			MustNot: []string{"The change does something the contract did not ask for.", scopeRefusal},
			Prompt:  new(conformanceRole),
			Model:   new("claude-fable-5-2[1m]"),
			Effort:  new("high"),
			Tools:   readOnlyTools(),
			Verify:  new(true),
		},
		{
			Name:  "integration",
			Stage: []string{StageEpic},
			MustNot: []string{
				"A task's change breaks an interface, ordering, lifecycle, configuration or data format " +
					"that another task's change relies on.",
			},
			Prompt: new(integrationRole),
			Model:  new("gpt-6.3-astra"), Harness: new("codex"),
			Effort: new("medium"),
			Tools:  readOnlyTools(),
			Verify: new(true),
		},
		{
			Name:  "security",
			Stage: []string{StageEpic},
			MustNot: []string{
				"The change introduces a security, data-loss or resource failure with a reachable precondition.",
			},
			Prompt: new(securityRole),
			Model:  new(opusModel),
			Effort: new("high"),
			Tools:  readOnlyTools(),
			Verify: new(true),
		},
		{
			// Verify is off: a refusal is taken as the reviewer's verdict, since no verifier runs for a release.
			Name:  "release",
			Stage: []string{StageRelease},
			MustNot: []string{
				"The candidate carries a clear danger to the release's destination that the contract did not anticipate.",
				scopeRefusal,
			},
			Prompt: new(releaseRole), Model: new(opusModel), Tools: readOnlyTools(), Verify: new(false),
		},
	}
	for i := range entries {
		entries[i].Source = defaultsSource
		entries[i].Index = i
	}
	return entries
}

// readOnlyTools returns the tools every default reviewer runs under: Read to read files and Bash to run commands. Its
// role text says it never edits. The list names only tools Claude Code 2.1.321 has.
func readOnlyTools() []string {
	return []string{"Read", "Bash"}
}

// Generate returns rs with the enabled conformance reviewer's must_nots extended, after its own, by one entry per
// exclusion: the contract's Must Not Ship entries, in order. Every other reviewer is returned unchanged. rs is not
// modified.
func Generate(rs []Reviewer, exclusions []string) []Reviewer {
	out := slices.Clone(rs)
	for i := range out {
		if out[i].Name != "conformance" || !out[i].Enabled {
			continue
		}
		added := make([]string, 0, len(exclusions))
		for _, exclusion := range exclusions {
			added = append(added, ruledOut+exclusion)
		}
		out[i].MustNot = slices.Concat(out[i].MustNot, added)
	}
	return out
}

// IsLegacyIntegration reports whether the entire inline definition matches the
// built-in integration reviewer stored before native routing. The old format
// lacks a default-tools bit. Fail closed on any variation, including other tools.
func IsLegacyIntegration(agent, agents string) bool {
	legacy := Reviewer{
		Name:   "integration",
		Model:  "chatgpt/astra",
		Effort: "medium",
		Prompt: integrationRole,
		Tools:  readOnlyTools(),
	}
	if agent != legacy.AgentName() {
		return false
	}
	expected, err := legacy.Agents()
	return err == nil && agents == expected
}
