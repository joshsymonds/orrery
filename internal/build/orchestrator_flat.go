package build

import (
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/evidence"
)

// flatOrchestratorSchema identifies steps already offered the required placeholders.
// Keep the bytes exact. The step host validates against the stored offer on restart.
const flatOrchestratorSchema = `{
  "title": "Implementer request decision",
  "description": "A rerun, grant or re_brief decision returns version, the task's new spec version, which every agent on the task reads, written as standing spec. A version may change any field of the task's spec (deliverable, files, test_changes, gate, evidence; an evidence change is red-checked at the task's base) but does not itself change the agreement. For agreement decisions use plan_decide separately. files adds the files it names to the task and remove drops the files it names from the task. writer names who writes the next try of a failed task.",
  "type": "object",
  "additionalProperties": false,
  "required": ["status", "evidence", "decision", "version", "writer", "after_tasks", "failure", "needs_files",
    "question", "reason"],
  "properties": {
    "status": {"type": "string", "enum": ["done", "blocked"]},
    "evidence": {"type": "string",
      "description": "What the request comes down to, each fact as file:line or the exact command and its output."},
    "decision": {"type": "string", "enum": ["", "rerun", "grant", "re_brief", "cannot_meet", "fail", "ask"]},
    "version": {
      "type": "object",
      "additionalProperties": false,
      "required": ["changed", "deliverable", "files", "remove", "test_changes", "gate", "evidence"],
      "properties": {
        "changed": {"type": "array",
          "items": {"type": "string", "enum": ["deliverable", "files", "test_changes", "gate", "evidence"]}},
        "deliverable": {"type": "string"},
        "files": {"type": "array", "items": {"type": "string"}},
        "remove": {"type": "array", "items": {"type": "string"}},
        "test_changes": {"type": "array", "items": {"type": "string"}},
        "gate": {"type": "string"},
        "evidence": {
          "type": "object",
          "properties": {
            "capture": {"type": "array", "items": {"type": "string"}},
            "limit": {"type": "integer"},
            "artifacts": {"type": "array", "items": {"type": "string"}},
            "supplied": {"type": "array", "items": {"type": "string"}},
            "conclusion": {"type": "string"},
            "judge": {"type": "string"},
            "kind": {"type": "string"},
            "tests": {"type": "array", "items": {"type": "string"}}
          },
          "required": ["capture", "limit", "artifacts", "supplied", "conclusion", "judge", "kind", "tests"],
          "additionalProperties": false
        }
      }
    },
    "writer": {"type": "string",
      "description": "For rerun, grant and re_brief use implementer to retain the current writer, or name an offered writer profile. Otherwise empty."},
    "after_tasks": {"type": "array", "items": {"type": "integer"}},
    "failure": {"type": "string",
      "description": "The task's failure as the planner reads it, for fail and cannot_meet; cause in the first sentence."},
    "needs_files": {"type": "array", "items": {"type": "string"}},
    "question": {
      "type": "object",
      "additionalProperties": false,
      "required": ["label", "text", "choices", "recommended", "why", "confidence", "catastrophe"],
      "properties": {
        "label": {"type": "string"},
        "text": {"type": "string"},
        "choices": {
          "type": "array",
          "items": {
            "type": "object",
            "additionalProperties": false,
            "required": ["id", "does"],
            "properties": {"id": {"type": "string"}, "does": {"type": "string"}}
          }
        },
        "recommended": {"type": "string"},
        "why": {"type": "string"},
        "confidence": {"type": "string", "enum": ["", "low", "medium", "high"]},
        "catastrophe": {"type": "string",
          "description": "On ask, explain in your own words what the owner alone must decide. Otherwise empty."}
      }
    },
    "reason": {"type": "string", "description": "Why this decision is right. Recorded as a decision of the epic."}
  }
}`

// dropPlaceholders lets a running step finish with its original shape rules.
// Blocked steps previously checked only the decision and evidence.
func (ret orchestratorReturn) dropPlaceholders() {
	if ret.Status == statusBlocked {
		decision := ret.fields["decision"]
		clear(ret.fields)
		if ret.Decision != "" {
			ret.fields["decision"] = decision
		}
		return
	}
	delete(ret.fields, "evidence")
	for _, f := range []field{
		{keyVersion, !ret.Version.empty()}, {"writer", ret.Writer != ""},
		{keyAfterTasks, len(ret.AfterTasks) > 0}, {"question", !ret.Question.empty()},
		{"failure", ret.Failure != ""}, {keyNeedsFiles, len(ret.NeedsFiles) > 0},
	} {
		if !f.set {
			delete(ret.fields, f.name)
		}
	}
}

// flatRefusals checks the explicit change list on steps still using the flat offer.
func (version orchestratorVersion) flatRefusals() []string {
	var refusals []string
	for i, name := range version.Changed {
		if slices.Index(version.Changed, name) < i {
			refusals = append(refusals, fmt.Sprintf("version.changed[%d]: %s is named twice", i, name))
		}
	}
	for _, item := range []field{
		{"deliverable", version.Deliverable != ""}, {keyFiles, len(version.Files) > 0},
		{"test_changes", len(version.TestChanges) > 0}, {"gate", version.Gate != ""},
		{"evidence", !itemEmpty(version.Evidence)},
	} {
		if item.set && !slices.Contains(version.Changed, item.name) {
			refusals = append(refusals, fmt.Sprintf("version.%s: not empty when changed does not name it", item.name))
		}
	}
	if len(version.Remove) > 0 && !slices.Contains(version.Changed, keyFiles) {
		refusals = append(refusals, "version.remove: not empty when changed does not name files")
	}
	return refusals
}

// empty reports whether every field of the question is empty, as a decision other than ask leaves it.
func (q orchestratorQuestion) empty() bool {
	return q.Label == "" && q.Text == "" && len(q.Choices) == 0 && q.Recommended == "" && q.Why == "" &&
		q.Confidence == "" && q.Catastrophe == ""
}

// empty reports whether every field of the version is zero, as a fail or an ask leaves it. A list is zero when it has
// no entries.
func (version orchestratorVersion) empty() bool {
	return len(version.Changed) == 0 && version.Deliverable == "" && len(version.Files) == 0 &&
		len(version.Remove) == 0 &&
		len(version.TestChanges) == 0 &&
		version.Gate == "" &&
		itemEmpty(version.Evidence)
}

// itemEmpty reports whether every field of item is zero, as a version that does not change its evidence leaves it.
func itemEmpty(item evidence.Item) bool {
	return len(item.Capture) == 0 && item.Limit == 0 && len(item.Artifacts) == 0 && len(item.Supplied) == 0 &&
		item.Conclusion == "" && item.Judge == "" && item.Kind == "" && len(item.Tests) == 0
}

// field is one field of a return and whether it is set.
type field struct {
	name string
	set  bool
}
