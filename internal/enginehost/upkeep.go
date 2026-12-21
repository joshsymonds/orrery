package enginehost

import (
	"bytes"
	"context"
	"encoding/json"
	jsonwire "encoding/json/v2"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// upkeepKey is the root property a step's return may carry its upkeep findings under.
const upkeepKey = "upkeep"

// upkeepDescription is the description of the upkeep property a step session's schema gives. It tells the model what
// upkeep is, that a finding of a failure listed as known names that failure's item, and that upkeep changes nothing
// about the return.
const upkeepDescription = "Failures or costs you met in this repository outside what you were asked to change, " +
	"such as a flake your own gate met. Give each with its identity, its package, test, file and kind, a " +
	"description, and the evidence you saw. A finding of a failure listed as known puts that item's id in item. " +
	"Give none when you met none. These change nothing about your return: its status and every other property are " +
	"judged as if upkeep were absent."

// UpkeepRecorder records a failure in the failure ledger of a repository. *store.Store satisfies it.
type UpkeepRecorder interface {
	RecordFailure(ctx context.Context, rec store.FailureRecord, at time.Time) error
}

// upkeepFinding is one upkeep finding a return carries, spelled as upkeepNode spells it. Item is the id of the known
// failure's item the finding reports, zero when it names none.
type upkeepFinding struct {
	Item        int64  `json:"item"`
	Package     string `json:"package"`
	Test        string `json:"test"`
	File        string `json:"file"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Evidence    string `json:"evidence"`
}

// upkeepSchema returns schema with the optional root property upkeep added. It is the schema a step session is
// given, so the model may return upkeep findings; the schema a step row stores stays as the caller gave it. A step's
// start checks schema as a step schema first (see checkStepSchema); a row written otherwise is widened the same way.
// A schema that already declares upkeep is refused, since the engine reads that property out of every return. It
// returns an error wrapping ErrBadSchema when schema is not a JSON object, its properties are not an object, or it
// declares upkeep.
func upkeepSchema(schema string) (string, error) {
	var root map[string]json.RawMessage
	if err := jsonwire.Unmarshal([]byte(schema), &root); err != nil {
		return "", fmt.Errorf("%w: read root object: %w", ErrBadSchema, err)
	}
	if root == nil {
		return "", fmt.Errorf("%w: root must be an object", ErrBadSchema)
	}
	var fields map[string]json.RawMessage
	raw, declared := root["properties"]
	if declared {
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			return "", fmt.Errorf("%w: root properties must be an object", ErrBadSchema)
		}
	}
	if _, reserved := fields[upkeepKey]; reserved {
		return "", fmt.Errorf("%w: root property %q is reserved for upkeep findings", ErrBadSchema, upkeepKey)
	}
	// Prepend the auxiliary property to the validated object. Re-encoding
	// fields through a map sorts every level and moves optional fields away
	// from the end of the provider grammar (see planner/action_args_test.go).
	properties, err := json.Marshal(map[string]any{upkeepKey: upkeepNode()})
	if err != nil {
		return "", fmt.Errorf("encode upkeep property: %w", err)
	}
	if len(fields) > 0 {
		properties[len(properties)-1] = ','
		properties = append(properties, raw[1:]...)
	}
	root["properties"] = properties
	widened, err := json.Marshal(root)
	if err != nil {
		return "", fmt.Errorf("encode step schema with upkeep: %w", err)
	}
	return string(widened), nil
}

// upkeepOffered reports whether a step is offered the upkeep property. A step with an epic records its findings under
// the epic. A read-only step records them under its repository, the one its detached worktree is cut from, so it is
// offered the property with no epic too. A writing step with no epic runs in a linked worktree, which is no repository,
// so it is offered none.
func upkeepOffered(epic string, readOnly bool) bool {
	return epic != "" || readOnly
}

// offeredSchema returns the schema a step session is given: schema with upkeep added (see upkeepSchema) when a step with
// epic and readOnly is offered upkeep, and schema as it is otherwise. A schema that declares upkeep is refused either
// way, since the engine reads that property out of every return.
func offeredSchema(schema, epic string, readOnly bool) (string, error) {
	widened, err := upkeepSchema(schema)
	if err != nil {
		return "", err
	}
	if !upkeepOffered(epic, readOnly) {
		return schema, nil
	}
	return widened, nil
}

// upkeepRepoOf returns the repository a step's upkeep is recorded under when the step names no epic (see recordUpkeep):
// the workspace of a read-only step, which its detached worktree is cut from, and empty for a writing step.
func upkeepRepoOf(readOnly bool, workspace string) string {
	if !readOnly {
		return ""
	}
	return workspace
}

// The keys a schema node is spelled with, and the fields of a finding that the upkeep node names. They are constants so
// the package does not repeat the literals.
const (
	nodeType        = "type"
	nodeDescription = "description"
	nodeKind        = "kind"
	nodeItem        = "item"
)

// upkeepNode returns the schema node of the upkeep property: an array of objects, each with the string package, test,
// file, kind, description and evidence it requires, a kind from store.FailureKinds, and the optional integer item.
func upkeepNode() map[string]any {
	kinds := store.FailureKinds()
	enum := make([]any, 0, len(kinds))
	for _, kind := range kinds {
		enum = append(enum, kind)
	}
	text := map[string]any{nodeType: schemaString}
	// The fields are the string properties every finding requires, in the order the node lists them.
	fields := []string{"package", "test", "file", nodeKind, nodeDescription, "evidence"}
	properties := make(map[string]any, len(fields)+1)
	required := make([]any, 0, len(fields))
	for _, name := range fields {
		properties[name] = text
		required = append(required, name)
	}
	properties[nodeKind] = map[string]any{nodeType: schemaString, enumKey: enum}
	properties[nodeItem] = map[string]any{nodeType: schemaInteger}
	return map[string]any{
		nodeType:        schemaArray,
		nodeDescription: upkeepDescription,
		"items": map[string]any{
			nodeType:               schemaObject,
			"additionalProperties": false,
			"properties":           properties,
			"required":             required,
		},
	}
}

// splitUpkeep returns value without its upkeep member, and the raw value of that member. Every other member keeps
// its bytes and its order. found is false, and value is returned as it is, when value is not exactly one JSON object
// with an upkeep member, so a return without upkeep is read as it was.
func splitUpkeep(value json.RawMessage) (rest, upkeep json.RawMessage, found bool) {
	dec := json.NewDecoder(bytes.NewReader(value))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return value, nil, false
	}
	var out bytes.Buffer
	out.WriteByte('{')
	kept := 0
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return value, nil, false
		}
		key, isKey := tok.(string)
		if !isKey {
			return value, nil, false
		}
		var member json.RawMessage
		if err = dec.Decode(&member); err != nil {
			return value, nil, false
		}
		if key == upkeepKey {
			upkeep, found = member, true
			continue
		}
		name, err := json.Marshal(key)
		if err != nil {
			return value, nil, false
		}
		if kept > 0 {
			out.WriteByte(',')
		}
		out.Write(name)
		out.WriteByte(':')
		out.Write(member)
		kept++
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return value, nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return value, nil, false
	}
	if !found {
		return value, nil, false
	}
	out.WriteByte('}')
	return json.RawMessage(out.Bytes()), upkeep, true
}

// readUpkeep returns the findings raw holds, which must match the upkeep property's schema node. It returns an error
// when raw is not an array of findings.
func readUpkeep(raw json.RawMessage) ([]upkeepFinding, error) {
	parsed, err := schemaValue(raw)
	if err != nil {
		return nil, fmt.Errorf("upkeep is not JSON: %w", err)
	}
	if validationErr := schemaValidate("$."+upkeepKey, upkeepNode(), parsed); validationErr != nil {
		return nil, validationErr
	}
	var findings []upkeepFinding
	if err = json.Unmarshal(raw, &findings); err != nil {
		return nil, fmt.Errorf("read upkeep findings: %w", err)
	}
	return findings, nil
}

// RepositoryModule returns the Go module path of the repository at dir on host: the path on the module line of dir's
// go.mod. It returns "" when go.mod cannot be read, or names no module, so a caller that keys packages by module path
// keeps them as given. An empty dir names no repository, so it returns "" too.
func RepositoryModule(ctx context.Context, host hostexec.Host, dir string) string {
	if dir == "" {
		return ""
	}
	gomod, err := host.ReadFile(ctx, filepath.Join(dir, "go.mod"))
	if err != nil {
		return ""
	}
	return goModulePath(gomod)
}

// goModulePath returns the path on the module line of gomod, a go.mod file's text, unquoted, or "" when it has none.
func goModulePath(gomod []byte) string {
	for _, line := range strings.Split(string(gomod), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "module" {
			continue
		}
		if path, err := strconv.Unquote(fields[1]); err == nil {
			return path
		}
		return fields[1]
	}
	return ""
}

// recordUpkeep takes the upkeep findings out of a step's return value and returns the value without them. That value
// is what the return is validated, checked, judged and stored as, so a return with upkeep ends exactly as the same
// return without it. When the step names an epic, or has a repository (see upkeepRepoOf), and a recorder is set, each
// finding is recorded in the failure ledger under that epic, or else under that repository, reported from the step
// under its task, at the step's revision, with its evidence as the key lines. A finding that names an item (its item)
// joins that item when it is open in the repository; otherwise it joins the open item of its identity or makes one. The
// record's Module is the module path of the step's directory (RepositoryModule), empty when it has none. Upkeep that
// cannot be read, and a write that fails, are logged and change nothing else.
func (r *stepRun) recordUpkeep(ctx context.Context, value json.RawMessage) json.RawMessage {
	rest, raw, found := splitUpkeep(value)
	if !found {
		return value
	}
	findings, err := readUpkeep(raw)
	if err != nil {
		r.logger.ErrorContext(ctx, "read upkeep of step", "step", r.id, "err", err)
		return rest
	}
	if r.upkeep == nil || (r.epic == "" && r.repository == "") {
		return rest
	}
	at := r.now()
	module := RepositoryModule(ctx, r.host, r.dir)
	for _, finding := range findings {
		rec := store.FailureRecord{
			Epic: r.epic, Repository: r.repository, Task: r.task, Source: r.id, Commit: r.start, Module: module,
			Ruling: store.FailureRulingUpkeep, KeyLines: finding.Evidence, Item: finding.Item,
			Identity: store.FailureIdentity{
				Package: finding.Package, Test: finding.Test, File: finding.File, Kind: finding.Kind,
				Description: finding.Description,
			},
		}
		if err = r.upkeep.RecordFailure(ctx, rec, at); err != nil {
			r.logger.ErrorContext(ctx, "record upkeep of step", "step", r.id, "err", err)
		}
	}
	return rest
}
