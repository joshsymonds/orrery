// Package stage holds the contract stage's roles, which any conversation runs through Orrery's own tools, records and
// rules: the scout, which answers one question read-only about a repository, and the steelman, which tests a draft
// contract in a discovery pass and a closure pass. Each runs under its role table. Only the closure pass can fall
// back: when steelman_closure is absent, it uses steelman.
package stage

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/roles"
)

// scoutRole, steelmanRole and steelmanClosureRole are the role tables for research, discovery and closure.
const (
	scoutRole           = "scout"
	steelmanRole        = "steelman"
	steelmanClosureRole = "steelman_closure"
)

// scoutContract is the role text of a scout, from scout.md.
//
//go:embed scout.md
var scoutContract string

// scoutSchema is the schema a scout's return must match, from scout.json.
//
//go:embed scout.json
var scoutSchema string

// steelmanContract is the role text of a steelman, from steelman.md.
//
//go:embed steelman.md
var steelmanContract string

//go:embed discovery.md
var discoveryContract string

//go:embed closure.md
var closureContract string

//go:embed closure.json
var closureSchema string

// steelmanSchema is the discovery offer.
//
//go:embed steelman.json
var steelmanSchema string

// roleAgent returns the agent role runs under: the name of the role the role file defines under role. There is no
// fallback: a role file without the role's table is an error. The error is wrapped with the role's name.
func roleAgent(getenv func(string) string, role string) (string, error) {
	r, err := roles.Get(getenv, role)
	if err != nil {
		return "", fmt.Errorf("%s role: %w", role, err)
	}
	return r.Name, nil
}

// ScoutStart returns the start of a scout step that answers question about repository at revision. The step is
// read-only and not scratch, with the scout schema and the done value "done". Its prompt is the scout contract, then
// checkout, the text that says which commit the scout reads, under a Checkout heading, then the question under a
// Question heading (scoutPrompt). The step runs under the scout role.
func ScoutStart(
	getenv func(string) string, repository, revision, checkout, question string,
) (enginehost.StepStart, error) {
	agent, err := roleAgent(getenv, scoutRole)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	return enginehost.StepStart{
		Agent:     agent,
		Prompt:    scoutPrompt(checkout, question),
		Schema:    scoutSchema,
		Workspace: repository,
		Revision:  revision,
		ReadOnly:  true,
		DoneValue: "done",
		Role:      "scout",
		Purpose:   "Research the design question at " + revision + ".",
	}, nil
}

// scoutPrompt returns a scout's prompt: the scout contract, then checkout under a Checkout heading and question under a
// Question heading.
func scoutPrompt(checkout, question string) string {
	// Keep the controller's source on one line, separate from the caller's question.
	checkout = strings.ReplaceAll(checkout, "\n", " ")
	return scoutContract + "\n## Checkout\n\n" + checkout + "\n\n## Question\n\n" + question
}

// SteelmanStart returns the start of a steelman discovery pass that tests the draft contract in prompt against
// repository. The step is read-only, with the steelman schema and the done value "done". Its prompt is the steelman
// contract, then prompt. The step runs under the steelman role.
func SteelmanStart(
	getenv func(string) string, repository, prompt string, contracts ...string,
) (enginehost.StepStart, error) {
	agent, err := roleAgent(getenv, steelmanRole)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	schema, err := steelmanOffer(steelmanSchema, contracts, nil)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	return steelmanStep(agent, repository, discoveryContract+prompt, schema, "Challenge the draft agreement."), nil
}

// SteelmanClosureStart returns the start of a steelman closure pass, as SteelmanStart does for discovery, except that it
// uses the steelman_closure table when present. Both passes are recorded as steelman.
func SteelmanClosureStart(
	getenv func(string) string, repository, prompt string, offered ...string,
) (enginehost.StepStart, error) {
	return steelmanClosureStart(getenv, repository, prompt, nil, offered)
}

func steelmanClosureStart(
	getenv func(string) string, repository, prompt string, contracts, offered []string,
) (enginehost.StepStart, error) {
	role, err := roles.GetOr(getenv, steelmanClosureRole, steelmanRole)
	if err != nil {
		return enginehost.StepStart{}, fmt.Errorf("%s role: %w", steelmanClosureRole, err)
	}
	schema, err := steelmanOffer(closureSchema, contracts, offered)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	return steelmanStep(role.Name, repository, closureContract+prompt, schema,
		"Check revisions against the frozen ledger."), nil
}

// Freeze the packet's contract and ledger IDs in the stored offer. The
// assignment survives later edits, dispositions and readoption unchanged.
func steelmanOffer(template string, contracts, offered []string) (string, error) {
	if template == steelmanSchema && len(contracts) == 0 {
		return template, nil
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal([]byte(template), &schema); err != nil {
		return "", fmt.Errorf("decode steelman schema: %w", err)
	}
	items := schema.Properties["findings"]
	if ledger := schema.Properties["ledger"]; ledger != nil {
		items = schema.Properties["concerns"]
		if len(offered) == 0 {
			delete(schema.Properties, "ledger")
			schema.Properties["verdict"].Enum = []any{"READY", "CHANGE_INDUCED_CONCERN"}
		} else {
			id := ledger.Items.Properties["id"]
			for _, item := range offered {
				id.Enum = append(id.Enum, item)
			}
		}
	}
	contract := items.Items.Properties["affects"].Items.Properties["contract"]
	for _, id := range contracts {
		contract.Enum = append(contract.Enum, id)
	}
	raw, err := json.Marshal(&schema)
	if err != nil {
		return "", fmt.Errorf("encode steelman schema: %w", err)
	}
	return string(raw), nil
}

// steelmanStep returns the start of a steelman pass under agent on prompt in repository.
func steelmanStep(agent, repository, prompt, schema, purpose string) enginehost.StepStart {
	return enginehost.StepStart{
		Agent:     agent,
		Prompt:    steelmanContract + prompt,
		Schema:    schema,
		Purpose:   purpose,
		Workspace: repository,
		ReadOnly:  true,
		DoneValue: "done",
		Role:      "steelman",
	}
}

// SteelmanReturn is the decoded return of one steelman pass. A list the return does not hold is empty, and a text it
// does not hold is "".
type SteelmanReturn struct {
	Status               string
	Pass                 string
	Verdict              string
	StrongestCase        string
	StrongestAlternative string
	Findings             []SteelmanFinding
	Ledger               []SteelmanLedgerItem
	Concerns             []SteelmanConcern
	EvidenceAndCoverage  string
	NotInspected         string
	AsksFor              string
	BlockedOn            string
}

// SteelmanRowRef names one row of a contract's body, as a finding or a concern concerns it.
type SteelmanRowRef struct {
	Contract string `json:"contract"`
	Row      string `json:"row"`
}

// SteelmanFinding is one discovery finding: the contract element it concerns, its impact, the evidence for it, the
// smallest contract change that resolves or records it, and the contract rows it concerns.
type SteelmanFinding struct {
	ID       string           `json:"id"`
	Contract string           `json:"contract"`
	Impact   string           `json:"impact"`
	Evidence string           `json:"evidence"`
	Change   string           `json:"change"`
	Affects  []SteelmanRowRef `json:"affects"`
}

// SteelmanLedgerItem is the closure pass's word on one ledger item: satisfied or not_satisfied, with its note.
type SteelmanLedgerItem struct {
	ID   string `json:"id"`
	Word string `json:"word"`
	Note string `json:"note"`
}

// SteelmanConcern is one concern a closure pass raises: the contract element it concerns, the text of the concern, the
// evidence for it, the smallest contract change that resolves it, and the contract rows it concerns.
type SteelmanConcern struct {
	ID       string           `json:"id"`
	Contract string           `json:"contract"`
	Text     string           `json:"text"`
	Evidence string           `json:"evidence"`
	Change   string           `json:"change"`
	Affects  []SteelmanRowRef `json:"affects"`
}

// DecodeSteelman decodes a steelman return's fields from its JSON object. A field the object lacks keeps its zero
// value. Text that is not a JSON object, or a field of the wrong type, is an error. Top-level fields are read by their
// schema names, not struct tags, because the repository's tag rule is camelCase and the schema's names are snake_case.
func DecodeSteelman(result string) (SteelmanReturn, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result), &fields); err != nil {
		return SteelmanReturn{}, fmt.Errorf("decode steelman return: %w", err)
	}
	var ret SteelmanReturn
	targets := []struct {
		name string
		dst  any
	}{
		{"status", &ret.Status},
		{"pass", &ret.Pass},
		{"verdict", &ret.Verdict},
		{"strongest_case", &ret.StrongestCase},
		{"strongest_alternative", &ret.StrongestAlternative},
		{"findings", &ret.Findings},
		{"ledger", &ret.Ledger},
		{"concerns", &ret.Concerns},
		{"evidence_and_coverage", &ret.EvidenceAndCoverage},
		{"not_inspected", &ret.NotInspected},
		{"asks_for", &ret.AsksFor},
		{"blocked_on", &ret.BlockedOn},
	}
	for _, target := range targets {
		raw, ok := fields[target.name]
		if !ok {
			continue
		}
		if err := json.Unmarshal(raw, target.dst); err != nil {
			return SteelmanReturn{}, fmt.Errorf("decode steelman return field %s: %w", target.name, err)
		}
	}
	return ret, nil
}
