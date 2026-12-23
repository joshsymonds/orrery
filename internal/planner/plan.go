// Package planner runs an epic's planner turns. It claims an epic with pending triggers that is neither paused, parked
// nor running, checks the plan each turn returns against the epic's Requirements, gates and judges, and tells the owner
// when an epic needs them.
package planner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// Schema is the ordinary planner offer. Keep every spontaneous choice available.
// The only optional property at each level comes last (see action_args_test.go).
// Encoded JSON keeps the provider grammar small. Validate it after restoration.
const Schema = planFields + verificationField + requiredFields + schemaEnd

const planFields = `{
	"type": "object",
	"properties": {
		"status": {"type": "string", "enum": ["done"]},
		"decisions": {"type": "array", "items": {"type": "string"}},
		"tasks": {
			"type": "array",
			"items": {
				"type": "object",
				"properties": {
					"title": {"type": "string"},
					"deliverable": {"type": "string"},
					"files": {"type": "array", "items": {"type": "string"}},
					"requirements": {"type": "array", "items": {"type": "string"}},
					"contributes": {"type": "array", "items": {"type": "string"}},
					"test_changes": {"type": "array", "items": {"type": "string"}},
					"gate": {"type": "string"},
					"evidence": {"type": "string"},
					"depends_on": {"type": "string"},
					"kind": {"type": "string"}
				},
				"required": ["title", "deliverable", "files", "requirements", "contributes", "test_changes", "gate", "evidence", "depends_on"],
				"additionalProperties": false
			}
		},
		"questions": {
			"type": "array",
			"items": {
				"type": "object",
				"properties": {
					"label": {"type": "string"},
					"text": {"type": "string"},
					"choices": {
						"type": "array",
						"items": {
							"type": "object",
							"properties": {
								"id": {"type": "string"},
								"does": {"type": "string"},
								"closes": {"type": "string"},
								"waits": {"type": "string"},
								"releases": {"type": "boolean"}
							},
							"required": ["id", "does", "closes", "waits", "releases"],
							"additionalProperties": false
						}
					},
					"recommended": {"type": "string"},
					"why": {"type": "string"},
					"catastrophe": {"type": "string", "enum": ["irreversible-step", "contract-cannot-hold", "premise-false", "cannot-proceed"]},
					"confidence": {"type": "string", "enum": ["low", "medium", "high"]},
					"replaces": {"type": "string"}
				},
				"required": ["label", "text", "choices", "recommended", "why", "catastrophe", "confidence", "replaces"],
				"additionalProperties": false
			}
		},
		"actions": {
			"type": "array",
			"items": {
				"type": "object",
				"properties": {
					"kind": {"type": "string"},
					"args": {"type": "string"},
					"reason": {"type": "string"}
				},
				"required": ["kind", "args", "reason"],
				"additionalProperties": false
			}
		},
		"outcome": {"type": "string", "enum": ["work", "wait", "complete"]},`

const verificationField = `
		"verification": {"type": "string"}
	},`

const requiredFields = `
	"required": ["status", "decisions", "tasks", "questions", "actions", "outcome"`

const schemaEnd = `],
	"additionalProperties": false
}`

// The prompt and the schema use the same snapshot. A turn can be woken by
// something else while the last turn's gap declarations still need a decision.
type turnFields struct {
	calls bool
	gaps  bool
}

func (held Held) fields(epic store.ChangeRow, triggers []store.EpicTrigger) turnFields {
	return turnFields{
		calls: slices.ContainsFunc(epic.Questions, takesCall),
		gaps: len(held.Declarations) != 0 || slices.ContainsFunc(triggers, func(trigger store.EpicTrigger) bool {
			return strings.HasPrefix(trigger.ID, gapTriggerPrefix)
		}),
	}
}

func (fields turnFields) schema() string {
	properties, required := planFields, requiredFields
	if fields.calls {
		properties += `"question_calls": {"type": "string"},`
		required += `, "question_calls"`
	}
	if fields.gaps {
		properties += `"unresolvable": {"type": "string"},`
		required += `, "unresolvable"`
	}
	return properties + verificationField + required + schemaEnd
}

// Return is the planner turn's return. Unresolvable is read by Parse from the key unresolvable, a JSON array written as a
// string, as args is; UnresolvableError is why that string did not read as an array, and check.go refuses it.
// QuestionCalls is read the same way from the key question_calls, and QuestionCallsError is why that string did not
// read. Verification is the selection as written. Omission retains the previous selection only
// on a turn with no new tasks. Outline is read for historical turns.
type Return struct {
	Status             string         `json:"status"`
	Decisions          []string       `json:"decisions"`
	Tasks              []Task         `json:"tasks"`
	Outline            string         `json:"outline"`
	Questions          []Question     `json:"questions"`
	Actions            []EngineAction `json:"actions"`
	Unresolvable       []Unresolvable `json:"-"`
	UnresolvableError  string         `json:"-"`
	QuestionCalls      []QuestionCall `json:"-"`
	QuestionCallsError string         `json:"-"`
	Outcome            string         `json:"outcome"`
	Verification       *string        `json:"verification"`
}

// QuestionCall is the planner's call on one open question a planner turn asked: the question as Q<n>, the call,
// store.CallStands when the question still waits on its answer or store.CallOvertaken when the epic went on without it,
// and the reason for the call.
type QuestionCall struct {
	Question string `json:"question"`
	Call     string `json:"call"`
	Reason   string `json:"reason"`
}

// Unresolvable is one gap of a gap trigger the planner cannot resolve without the owner: the gap's key, the reason the
// planner gives, and the recommendation, release or correct.
type Unresolvable struct {
	Gap         string `json:"gap"`
	Reason      string `json:"reason"`
	Recommended string `json:"recommended"`
}

// EngineAction is one action the planner asks the engine to carry out: its kind, the node, task, close, replacing epic,
// Requirement, evidence item, deliverable, files and reviewer its kind uses, the descendants a split names, the words a
// wait waits for with its conditions, check and max, and the planner's reason. check.go lists the fields each kind uses.
// The return carries the fields a kind uses as args, a JSON object written as a string, so that the schema the model is
// held to stays one small fixed shape however many kinds there are; Parse reads args into these fields. Check and Max
// are the Go durations their args give as text, as ReadWaitSpec reads them. Args is the args as the return wrote them,
// which ReadWaitSpec reads whole. ArgsError is why args did not read, and Unknown lists the keys of args that no kind
// uses; check.go refuses either.
type EngineAction struct {
	Kind        string                `json:"kind"`
	Node        string                `json:"-"`
	Task        int64                 `json:"-"`
	Close       string                `json:"-"`
	By          string                `json:"-"`
	Requirement string                `json:"-"`
	Item        evidence.Item         `json:"-"`
	Deliverable string                `json:"-"`
	Files       []string              `json:"-"`
	Remove      []string              `json:"-"`
	Reviewer    string                `json:"-"`
	Split       []Descendant          `json:"-"`
	For         string                `json:"-"`
	Until       []store.WaitCondition `json:"-"`
	Check       string                `json:"-"`
	Max         string                `json:"-"`
	Args        string                `json:"args"`
	Reason      string                `json:"reason"`
	ArgsError   string                `json:"-"`
	Unknown     []string              `json:"-"`

	// A nil list is absent. An empty depends_on clears the task's prerequisites.
	DependsOn  []int64                `json:"-"`
	Dependents []store.SplitDependent `json:"-"`
}

// Descendant is one task a split action gives in place of the task it splits. readDescendants reads
// its test_changes, writer selection and additional_evidence by their wire keys, as for a task.
type Descendant struct {
	Writer             string          `json:"-"`
	WriterReason       string          `json:"-"`
	AdditionalEvidence []evidence.Item `json:"-"`
	Title              string          `json:"title"`
	Deliverable        string          `json:"deliverable"`
	Files              []string        `json:"files"`
	TestChanges        []string        `json:"-"`
	Claims             []string        `json:"claims"`
	Contributes        []string        `json:"contributes"`
	Gate               string          `json:"gate"`
	Evidence           evidence.Item   `json:"evidence"`
}

// The keys an action's args may hold, by the names the role text gives them.
const (
	argNode        = "node"
	argTask        = "task"
	argClose       = "close"
	argBy          = "by"
	argRequirement = "requirement"
	argItem        = "item"
	argDeliverable = "deliverable"
	argFiles       = "files"
	argRemove      = "remove"
	argReviewer    = "reviewer"
	argTasks       = "tasks"
	argDependsOn   = "depends_on"
	argDependents  = "dependents"
	argFor         = "for"
	argUntil       = "until"
	argCheck       = "check"
	argMax         = "max"
)

// readArgs fills action's fields from args, a JSON object written as a string. Blank args reads as no fields. args that is
// not a JSON object, or holds a key whose value is not of its field's type, leaves the fields empty and sets ArgsError; an
// item with a key an evidence item does not have is such a value, and so is a descendant of tasks with one. Keys
// outside the list above are listed in Unknown, and so are for, until, check and max, which are read into their
// fields and listed too: checkAction takes them out of the refusal on a kind that uses them, a wait, and refuses them on
// any other kind as it refuses any key no kind uses.
func readArgs(action *EngineAction) {
	args := action.Args
	if strings.TrimSpace(args) == "" {
		return
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &keys); err != nil {
		action.ArgsError = "not a JSON object: " + err.Error()
		return
	}
	var read EngineAction
	fields := map[string]any{
		argNode: &read.Node, argTask: &read.Task, argClose: &read.Close, argBy: &read.By,
		argRequirement: &read.Requirement, argItem: &read.Item, argDeliverable: &read.Deliverable,
		argFiles: &read.Files, argRemove: &read.Remove, argReviewer: &read.Reviewer,
		argDependsOn: &read.DependsOn, argDependents: &read.Dependents,
		argFor: &read.For, argUntil: &read.Until, argCheck: &read.Check, argMax: &read.Max,
	}
	for key, value := range keys {
		if key == argTasks {
			descendants, err := readDescendants(value)
			if err != nil {
				action.ArgsError = key + ": " + err.Error()
				return
			}
			read.Split = descendants
			continue
		}
		field, known := fields[key]
		if !known || slices.Contains([]string{argFor, argUntil, argCheck, argMax}, key) {
			action.Unknown = append(action.Unknown, key)
		}
		if !known {
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader(value))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(field); err != nil {
			action.ArgsError = key + ": " + err.Error()
			return
		}
	}
	slices.Sort(action.Unknown)
	action.Node, action.Task, action.Close, action.By = read.Node, read.Task, read.Close, read.By
	action.Requirement, action.Item, action.Deliverable = read.Requirement, read.Item, read.Deliverable
	action.Files, action.Remove = read.Files, read.Remove
	action.Reviewer, action.Split = read.Reviewer, read.Split
	action.DependsOn, action.Dependents = read.DependsOn, read.Dependents
	action.For, action.Until, action.Check, action.Max = read.For, read.Until, read.Check, read.Max
}

// readDescendants reads the split's tasks array, refusing malformed or unknown fields by descendant index.
func readDescendants(value json.RawMessage) ([]Descendant, error) {
	var objects []map[string]json.RawMessage
	if err := json.Unmarshal(value, &objects); err != nil {
		return nil, fmt.Errorf("not an array of objects: %w", err)
	}
	var descendants []Descendant
	for i, object := range objects {
		var descendant Descendant
		if err := takeSelection(
			object,
			&descendant.Writer,
			&descendant.WriterReason,
			&descendant.AdditionalEvidence,
		); err != nil {
			return nil, fmt.Errorf("descendant %d: %w", i, err)
		}
		if raw, ok := object["test_changes"]; ok {
			if err := json.Unmarshal(raw, &descendant.TestChanges); err != nil {
				return nil, fmt.Errorf("descendant %d: test_changes: %w", i, err)
			}
			delete(object, "test_changes")
		}
		rest, err := json.Marshal(object)
		if err != nil {
			return nil, fmt.Errorf("descendant %d: %w", i, err)
		}
		decoder := json.NewDecoder(bytes.NewReader(rest))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&descendant); err != nil {
			return nil, fmt.Errorf("descendant %d: %w", i, err)
		}
		descendants = append(descendants, descendant)
	}
	return descendants, nil
}

// Question is one question the planner asks the owner: its label, its text, the choices it declares, the choice it
// recommends with why and how confidently, the catastrophe it names, one of the four kinds check.go lists, and the
// question it replaces, "" or Q<n>.
type Question struct {
	Label       string   `json:"label"`
	Text        string   `json:"text"`
	Choices     []Choice `json:"choices"`
	Recommended string   `json:"recommended"`
	Why         string   `json:"why"`
	Catastrophe string   `json:"catastrophe"`
	Confidence  string   `json:"confidence"`
	Replaces    string   `json:"replaces"`
}

// Choice is one choice a question declares: its id, what choosing it does, and closes, the ids of the open ledger
// findings that choosing it settles with no code change, separated by commas, or blank when it closes none. The closure
// round closes each of them on that answer. closes is one string the engine splits (closesOf), as an action's args is,
// so that the schema keeps the size the API compiles (TestPlannerSchemaMatchesFixture). waits is the wait spec
// choosing it holds the epic to, a JSON object written as a string, blank for none, and releases is true for a choice
// that releases the epic. The store carries both on the choice.
type Choice struct {
	ID       string `json:"id"`
	Does     string `json:"does"`
	Closes   string `json:"closes"`
	Waits    string `json:"waits"`
	Releases bool   `json:"releases"`
}

// closesOf returns the finding ids a choice's closes names, in order, each with its surrounding spaces trimmed. A blank
// closes names none. An id left empty between commas stays, as "", for the store to refuse.
func closesOf(closes string) []string {
	if strings.TrimSpace(closes) == "" {
		return nil
	}
	ids := strings.Split(closes, ",")
	for i, id := range ids {
		ids[i] = strings.TrimSpace(id)
	}
	return ids
}

// Task is one task the planner proposes for the epic. Its evidence string holds the writer choice, primary
// item and further proofs. EvidenceError is why a string did not read, and check.go refuses it. DependsOn is the tasks
// this one depends on, each a T<n> of the epic or the title of a task of the return. Parse reads it from the key
// depends_on, a string containing an array or grouped links. Check refuses DependsOnError.
type Task struct {
	Writer             string          `json:"-"`
	WriterReason       string          `json:"-"`
	AdditionalEvidence []evidence.Item `json:"-"`

	Title            string        `json:"title"`
	Kind             string        `json:"kind"` // "" for an ordinary task, or store.TaskKindDesign
	Deliverable      string        `json:"deliverable"`
	Files            []string      `json:"files"`
	Requirements     []string      `json:"requirements"`
	Contributes      []string      `json:"contributes"`
	TestChanges      []string      `json:"-"` // read by Parse from the key test_changes
	DependsOn        []string      `json:"-"` // read by Parse from the key depends_on
	DependsOnError   string        `json:"-"`
	IntegrationGroup int64         `json:"-"`
	Gate             string        `json:"gate"`
	Evidence         evidence.Item `json:"evidence"`
	EvidenceError    string        `json:"-"`
}

// UnmarshalJSON reads a task's evidence string. An old single-item object still decodes, without a
// writer choice. A value of the evidence key that is neither a string nor an object is a parse error.
func (task *Task) UnmarshalJSON(raw []byte) error {
	type plain Task
	var shadow struct {
		plain
		EvidenceValue json.RawMessage `json:"evidence"`
	}
	if err := json.Unmarshal(raw, &shadow); err != nil {
		return fmt.Errorf("task: %w", err)
	}
	*task = Task(shadow.plain)
	if len(shadow.EvidenceValue) == 0 {
		return nil
	}
	var text string
	if err := json.Unmarshal(shadow.EvidenceValue, &text); err == nil {
		task.readSlice(text)
		return nil
	}
	if err := json.Unmarshal(shadow.EvidenceValue, &task.Evidence); err != nil {
		return fmt.Errorf("task evidence: %w", err)
	}
	return nil
}

// decodeEvidence reads text as one evidence object whose keys are the item's, as readArgs reads an action's item, so
// an unknown key is refused. Blank text reads as an empty item. Text that is not such an object gives an empty item and
// the reason it did not read.
func decodeEvidence(text string) (evidence.Item, string) {
	var item evidence.Item
	if strings.TrimSpace(text) == "" {
		return item, ""
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&item); err != nil {
		return evidence.Item{}, err.Error()
	}
	if _, err := decoder.Token(); err != io.EOF {
		return evidence.Item{}, "data after the JSON object"
	}
	return item, ""
}

// Parse decodes a planner return from raw JSON. It refuses input that is not valid JSON, an unresolvable or a
// question_calls that is not a string, a task's depends_on that is not a string, and a task's evidence that is neither a
// string nor an object. A
// task's test_changes is read by its key, as the schema spells it, since the package's JSON tags are camel case. Its
// depends_on is read by its key and then by readDependsOn, and its evidence by Task.UnmarshalJSON. Each action's fields
// are read from its args (readArgs), the unresolvable list from its string (readUnresolvable), and the question calls
// from theirs (readQuestionCalls).
func Parse(raw json.RawMessage) (Return, error) {
	var ret Return
	if err := json.Unmarshal(raw, &ret); err != nil {
		return Return{}, fmt.Errorf("planner return: %w", err)
	}
	var keyed struct {
		Tasks        []map[string]json.RawMessage `json:"tasks"`
		Unresolvable json.RawMessage              `json:"unresolvable"`
	}
	if err := json.Unmarshal(raw, &keyed); err != nil {
		return Return{}, fmt.Errorf("planner return: %w", err)
	}
	for i, task := range keyed.Tasks {
		value, ok := task["test_changes"]
		if !ok {
			continue
		}
		if err := json.Unmarshal(value, &ret.Tasks[i].TestChanges); err != nil {
			return Return{}, fmt.Errorf("planner return: tasks[%d] test_changes: %w", i, err)
		}
	}
	if err := readDependsOnKeys(&ret, keyed.Tasks); err != nil {
		return Return{}, err
	}
	for i := range ret.Actions {
		readArgs(&ret.Actions[i])
	}
	if len(keyed.Unresolvable) > 0 {
		var text string
		if err := json.Unmarshal(keyed.Unresolvable, &text); err != nil {
			return Return{}, fmt.Errorf("planner return: unresolvable: %w", err)
		}
		readUnresolvable(&ret, text)
	}
	if err := readQuestionCallsKey(&ret, raw); err != nil {
		return Return{}, err
	}
	return ret, nil
}

// readQuestionCallsKey reads the question_calls key of raw, a planner return, into ret as readQuestionCalls reads its
// string. The key is read by its name, as the schema spells it, since the package's JSON tags are camel case. A return
// without the key has no calls, and a key that is not a string is an error of the whole return.
func readQuestionCallsKey(ret *Return, raw json.RawMessage) error {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return fmt.Errorf("planner return: %w", err)
	}
	value, ok := keys["question_calls"]
	if !ok {
		return nil
	}
	var text string
	if err := json.Unmarshal(value, &text); err != nil {
		return fmt.Errorf("planner return: question_calls: %w", err)
	}
	readQuestionCalls(ret, text)
	return nil
}

// readQuestionCalls fills ret's QuestionCalls from text, the question_calls string of a return, a JSON array of objects
// with question, call and reason. Blank text reads as no calls. Text that is not such an array leaves the calls empty and
// sets QuestionCallsError, why it did not read.
func readQuestionCalls(ret *Return, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	calls, err := decodeArray[QuestionCall](text)
	if err != nil {
		ret.QuestionCallsError = err.Error()
		return
	}
	ret.QuestionCalls = calls
}

// readUnresolvable fills ret's Unresolvable from text, the unresolvable string of a return, a JSON array of objects with
// gap, reason and recommended. Blank text reads as an empty list. Text that is not such an array leaves the list empty and
// sets UnresolvableError, why it did not read.
func readUnresolvable(ret *Return, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	entries, err := decodeArray[Unresolvable](text)
	if err != nil {
		ret.UnresolvableError = err.Error()
		return
	}
	ret.Unresolvable = entries
}

// readDependsOnKeys reads the depends_on key of each task of ret, whose keys are tasks, as readDependsOn reads its string.
// A key that is not a string is an error of the whole return.
func readDependsOnKeys(ret *Return, tasks []map[string]json.RawMessage) error {
	for i, task := range tasks {
		value, ok := task["depends_on"]
		if !ok {
			continue
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return fmt.Errorf("planner return: tasks[%d] depends_on: %w", i, err)
		}
		readDependsOn(&ret.Tasks[i], text)
	}
	return nil
}

// Independent tasks name only their prerequisites. A joint handoff also
// needs a turn-local group and an explicit (possibly empty) list of prerequisites.
func readDependsOn(task *Task, text string) {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "{") {
		var links store.TaskLinks[string]
		if err := decodeFields([]byte(text), &links); err != nil {
			task.DependsOnError = err.Error()
		} else if links.IntegrationGroup <= 0 || links.Requires == nil {
			task.DependsOnError = "give a positive integration_group and a requires array"
		} else {
			task.IntegrationGroup = links.IntegrationGroup
			task.DependsOn = links.Requires
		}
		return
	}
	if text == "" {
		return
	}
	var names []string
	if err := json.Unmarshal([]byte(text), &names); err != nil {
		task.DependsOnError = err.Error()
		return
	}
	if names == nil {
		task.DependsOnError = "null is not an array"
		return
	}
	if len(names) > 0 {
		task.DependsOn = names
	}
}

// decodeArray decodes text as one JSON array of objects of type E, whose only keys are those E's tags name. A null, any
// value that is not an array, and data after the array are refused.
func decodeArray[E any](text string) ([]E, error) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	var entries []E
	if err := decoder.Decode(&entries); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if entries == nil {
		return nil, errors.New("not a JSON array")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("data after the JSON array")
	}
	return entries, nil
}
