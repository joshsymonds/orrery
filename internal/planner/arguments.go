package planner

import (
	"encoding/json/jsontext"
	jsonwire "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// Encoded fields have no nullable members. Only an omitted optional key
// supplies a default. Check before null or an unused zero disappears into a
// Go value. json/v2 also rejects duplicate names and matches case exactly.
func decodeFields(raw []byte, dst any) error {
	nonNull := jsonwire.UnmarshalFromFunc(func(dec *jsontext.Decoder, _ any) error {
		if dec.PeekKind() == 'n' {
			return errors.New("null is not a value here, omit unused fields")
		}
		return errors.ErrUnsupported
	})
	err := jsonwire.Unmarshal(raw, dst, jsonwire.RejectUnknownMembers(true), jsonwire.WithUnmarshalers(nonNull))
	if err != nil {
		return fmt.Errorf("read fields: %w", err)
	}
	return nil
}

// The outer schema supplies kind and reason. Check uses the decoded values
// for required fields and meaning. Here even an empty key must belong to
// this action. Choice waits use exactly the same grammar as wait actions.
func checkArgs(kind, args string) error {
	allowed, known := actionFields(kind)
	if !known {
		return fmt.Errorf("unknown action %q", kind)
	}
	if len(allowed) == 0 && strings.TrimSpace(args) == "" {
		return nil
	}
	var fields map[string]jsontext.Value
	if err := decodeFields([]byte(args), &fields); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if !slices.Contains(allowed, name) {
			return fmt.Errorf("omit %q on %s", name, kind)
		}
		if err := checkArgument(name, fields[name]); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func checkArgument(name string, raw jsontext.Value) error {
	switch name {
	case argTask:
		return decodeFields(raw, new(int64))
	case argDependsOn:
		return decodeFields(raw, new([]int64))
	case argDependents:
		return decodeFields(raw, new([]store.SplitDependent))
	case argFiles, argRemove:
		return decodeFields(raw, new([]string))
	case argTasks:
		// Descendant hides the fields that Parse takes by their wire names.
		type splitFields struct {
			Descendant
			Writer  string          `json:"writer"`
			Why     string          `json:"writer_reason"`       //nolint:tagliatelle // Planner wire key.
			Proofs  []evidence.Item `json:"additional_evidence"` //nolint:tagliatelle // Planner wire key.
			Changes []string        `json:"test_changes"`        //nolint:tagliatelle // Planner wire key.
		}
		return decodeFields(raw, new([]splitFields))
	case argItem:
		var item evidence.Item
		if err := decodeFields(raw, &item); err != nil {
			return err
		}
		if item.Kind == "" {
			return errors.New("give the whole evidence item including kind, or omit item on an unchanged approach")
		}
		return nil
	case argUntil:
		return checkConditions(raw)
	default:
		return decodeFields(raw, new(string))
	}
}

// ReadWaitSpec validates the values and durations. It cannot distinguish a
// missing discriminator from a second discriminator set to its zero value.
func checkConditions(raw jsontext.Value) error {
	var conditions []map[string]jsontext.Value
	if err := decodeFields(raw, &conditions); err != nil {
		return err
	}
	for i, fields := range conditions {
		keys := slices.Sorted(maps.Keys(fields))
		switch strings.Join(keys, ",") {
		case "task", "epic", "contains,ref,repository", "path,ref,repository", "path,ref,repository,text":
		default:
			return fmt.Errorf(
				"[%d]: give only epic, task, or repository and ref with contains or path and optional text",
				i,
			)
		}
	}
	return decodeFields(raw, new([]store.WaitCondition))
}

func encodedQuestionRefusals(ret Return) []string {
	var failures []string
	if len(ret.Questions) > 0 && ret.Outcome == store.PlanOutcomeComplete {
		failures = append(failures, "questions: keep the owner question and choose work or wait while it is open")
	}
	for i, question := range ret.Questions {
		if strings.TrimSpace(question.Text) == "" || strings.TrimSpace(question.Why) == "" {
			failures = append(
				failures,
				fmt.Sprintf("questions[%d]: give the question and why you recommend the choice", i),
			)
		}
		for j, choice := range question.Choices {
			if strings.TrimSpace(choice.ID) == "" || strings.TrimSpace(choice.Does) == "" {
				failures = append(failures, fmt.Sprintf("questions[%d].choices[%d]: give id and does", i, j))
			}
			if choice.Waits == "" {
				continue
			}
			prefix := fmt.Sprintf("questions[%d].choices[%d].waits", i, j)
			if err := checkArgs(store.ActionWait, choice.Waits); err != nil {
				failures = append(failures, prefix+": "+err.Error())
			}
		}
	}
	return failures
}

func waitTargets(prefix string, spec store.WaitSpec, epic store.ChangeRow) []string {
	var failures []string
	for i, condition := range spec.Until {
		if condition.Epic != "" && condition.Epic == epic.ID {
			failures = append(failures, fmt.Sprintf("%s until[%d]: a Change cannot wait on itself", prefix, i))
		}
		if condition.Task != 0 {
			if reason := waitTaskReason(epic.Tasks, condition.Task); reason != "" {
				failures = append(failures, fmt.Sprintf("%s until[%d].task: T%d %s", prefix, i, condition.Task, reason))
			}
		}
	}
	return failures
}

// Only compare wait targets to mutable task state at intake.
func checkWaitTargets(ret Return, epic store.ChangeRow) []string {
	var failures []string
	for i, question := range ret.Questions {
		for j, choice := range question.Choices {
			if choice.Waits != "" {
				spec, _ := store.ReadWaitSpec(choice.Waits)
				prefix := fmt.Sprintf("questions[%d].choices[%d].waits", i, j)
				failures = append(failures, waitTargets(prefix, spec, epic)...)
			}
		}
	}
	for i, action := range ret.Actions {
		if action.Kind == store.ActionWait {
			failures = append(failures, waitTargets(fmt.Sprintf("actions[%d] wait", i), waitSpecOf(action), epic)...)
		}
	}
	return failures
}

func encodedActionRefusals(ret Return) []string {
	var failures []string
	for i, action := range ret.Actions {
		// A finished step reaches settlement without the live Check.
		if lines := checkAction(i, action); len(lines) != 0 {
			failures = append(failures, lines...)
			continue
		}
		prefix := fmt.Sprintf("actions[%d] %s args", i, action.Kind)
		if err := checkArgs(action.Kind, action.Args); err != nil {
			failures = append(failures, prefix+": "+err.Error())
		}
	}
	for i, decision := range ret.Decisions {
		if strings.TrimSpace(decision) == "" {
			failures = append(
				failures,
				fmt.Sprintf("decisions[%d]: provide a choice with its reason or omit the entry", i),
			)
		}
	}
	return failures
}
