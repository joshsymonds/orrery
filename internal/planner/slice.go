package planner

import (
	"encoding/json"
	jsonwire "encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	writerKey  = "writer"
	reasonKey  = "writer_reason"
	primaryKey = "primary"
	proofsKey  = "additional_evidence"
)

// sliceRefusal prevents an already-ended step from storing a partial decode. A live step gets
// those field errors from Check, along with every other correction on the return.
func sliceRefusal(ret Return, resolve Resolver) string {
	for i, task := range ret.Tasks {
		if task.DependsOnError != "" {
			return fmt.Sprintf("tasks[%d] depends_on: %s", i, task.DependsOnError)
		}
		if task.EvidenceError != "" {
			return fmt.Sprintf("tasks[%d] evidence: %s", i, task.EvidenceError)
		}
	}
	for i, action := range ret.Actions {
		if action.Kind == store.ActionSplit && action.ArgsError != "" {
			return fmt.Sprintf("actions[%d] split args: %s", i, action.ArgsError)
		}
	}
	return strings.Join(writerRefusals(ret, resolve), "\n")
}

// writerRefusals is shared by live return checks and settlement of already-ended steps. Only a
// proposal of new work needs the catalog: completed plans and pending actions keep their selections.
func writerRefusals(ret Return, resolve Resolver) []string {
	if len(ret.Tasks) == 0 && !slices.ContainsFunc(ret.Actions, func(action EngineAction) bool {
		return action.Kind == store.ActionSplit
	}) {
		return nil
	}
	profiles, err := resolve.Writers()
	if err != nil {
		return []string{err.Error()}
	}
	return checkWriters(ret, profiles)
}

// checkWriters checks eligibility only; relative cost, quality and task size are the planner's decisions.
// Give the format and current choices once, including for steps that never saw the new role text.
func checkWriters(ret Return, profiles roles.File) []string {
	var lines []string
	check := func(at, name, why string) {
		if _, err := profiles.Writer(name); err != nil {
			lines = append(lines, fmt.Sprintf("%s writer: %q is not an eligible writer profile", at, name))
		}
		if strings.TrimSpace(why) == "" {
			lines = append(lines, at+" writer_reason: explain why this writer fits the slice")
		}
	}
	for i, task := range ret.Tasks {
		check(fmt.Sprintf("tasks[%d]", i), task.Writer, task.WriterReason)
	}
	for i, action := range ret.Actions {
		for j, task := range action.Split {
			check(fmt.Sprintf("actions[%d] tasks[%d]", i, j), task.Writer, task.WriterReason)
		}
	}
	if len(lines) != 0 {
		lines[0] += `. Write task evidence as a JSON string containing ` +
			`{"writer":"<profile>","writer_reason":"<why>","primary":<evidence item>,"additional_evidence":[]}. ` +
			`On split descendants put writer and writer_reason beside the evidence object. Writer profiles:` +
			"\n" + strings.Join(writerLines(profiles), "\n")
	}
	return lines
}

func writerLines(profiles roles.File) []string {
	choices := profiles.WriterLines()
	if len(choices) == 0 {
		return []string{"No writer profiles are configured; a writer needs a nonempty writer_guide in the role file."}
	}
	return choices
}

// readSlice keeps the accepted grammar: the writer and proofs occupy one evidence string. A
// legacy item still decodes, but supplies no writer, so a live return receives the correction above.
func (task *Task) readSlice(text string) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &fields); err != nil || fields[primaryKey] == nil {
		task.Evidence, task.EvidenceError = decodeEvidence(text)
		return
	}
	item, reason := decodeEvidence(string(fields[primaryKey]))
	if reason != "" {
		task.EvidenceError = "primary: " + reason
		return
	}
	delete(fields, primaryKey)
	if err := takeSelection(fields, &task.Writer, &task.WriterReason, &task.AdditionalEvidence); err != nil {
		task.EvidenceError = err.Error()
		return
	}
	for name := range fields {
		task.EvidenceError = "unknown slice field: " + name
		return
	}
	task.Evidence = item
}

// takeSelection reads and removes the fields common to a task's evidence string and a split
// descendant. Both formats reject unknown fields inside additional proofs, just as for the primary.
func takeSelection(fields map[string]json.RawMessage, writer, why *string, proofs *[]evidence.Item) error {
	for key, dst := range map[string]*string{writerKey: writer, reasonKey: why} {
		if raw, ok := fields[key]; ok {
			if err := json.Unmarshal(raw, dst); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
			delete(fields, key)
		}
	}
	if raw, ok := fields[proofsKey]; ok {
		items, err := decodeArray[evidence.Item](string(raw))
		if err != nil {
			return fmt.Errorf("additional_evidence: %w", err)
		}
		if len(items) > 0 {
			*proofs = items
		}
		delete(fields, proofsKey)
	}
	return nil
}

// MarshalJSON writes the same task fields Parse reads, including the nested evidence and dependency strings.
func (task *Task) MarshalJSON() ([]byte, error) {
	// Omit unused item fields and encode required lists as arrays, even
	// when empty. Keep the same distinction when serializing a fixture.
	payload, err := jsonwire.Marshal(map[string]any{
		writerKey:  task.Writer,
		reasonKey:  task.WriterReason,
		primaryKey: task.Evidence,
		proofsKey:  task.AdditionalEvidence,
	}, jsonwire.Deterministic(true), jsonwire.OmitZeroStructFields(true))
	if err != nil {
		return nil, fmt.Errorf("task evidence: %w", err)
	}
	depends := ""
	if len(task.DependsOn) > 0 || task.IntegrationGroup != 0 {
		var links any = task.DependsOn
		if task.IntegrationGroup != 0 {
			links = store.TaskLinks[string]{Requires: task.DependsOn, IntegrationGroup: task.IntegrationGroup}
		}
		names, encodeErr := jsonwire.Marshal(links)
		if encodeErr != nil {
			return nil, fmt.Errorf("task dependencies: %w", encodeErr)
		}
		depends = string(names)
	}
	raw, err := jsonwire.Marshal(map[string]any{
		"title": task.Title, "kind": task.Kind, "deliverable": task.Deliverable, "files": task.Files,
		"requirements": task.Requirements, "contributes": task.Contributes, "test_changes": task.TestChanges,
		"gate": task.Gate, "evidence": string(payload), "depends_on": depends,
	}, jsonwire.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("task: %w", err)
	}
	return raw, nil
}

// checkAdditional holds every extra proof to the same checks. Closure is a distinct correction-only verdict.
func checkAdditional(prefix string, primary evidence.Item, items []evidence.Item, judge func(string) error) []string {
	var lines []string
	if len(items) > 0 && primary.Kind == evidence.KindClosure {
		return []string{prefix + " additional_evidence: closure must stand alone"}
	}
	for i, item := range items {
		at := fmt.Sprintf("%s additional_evidence[%d]", prefix, i)
		if item.Kind == evidence.KindClosure {
			lines = append(lines, at+": closure must stand alone")
		}
		for _, line := range evidence.CheckTask(item) {
			lines = append(lines, at+"."+line)
		}
		if strings.TrimSpace(item.Judge) != "" {
			if err := judge(item.Judge); err != nil {
				lines = append(lines, at+".judge: "+err.Error())
			}
		}
	}
	return lines
}
