package build

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// OrchestratorRole is the role text of an orchestrator step: the read-only step that decides what happens to a task
// whose implementer's request orreryd could not settle by rule.
//
//go:embed orchestrator.md
var OrchestratorRole string

// The roles in the role file an orchestrator step runs under: orchestrator, or the planner's agent when the role file
// names no orchestrator. An exceptional run's ruling runs under exceptional, which falls back to those two in turn.
const (
	roleOrchestrator = "orchestrator"
	rolePlanner      = "planner"
	roleExceptional  = "exceptional"
)

// The decisions an orchestrator's return makes. A rerun, grant or re_brief decision reruns the implementer on a request,
// which keeps its try, or, when its writer is the orchestrator, ends that try and starts the orchestrator's; it starts
// the next try on a failed one, which the writer names; a re_brief may add and remove files. A fail or cannot_meet
// decision ends the try and hands the task to the planner: cannot_meet confirms that the task's spec cannot be met as
// written, and fail that the attempt cannot finish it. An ask puts a question to the owner.
const (
	decisionRerun      = "rerun"
	decisionGrant      = "grant"
	decisionReBrief    = "re_brief"
	decisionCannotMeet = "cannot_meet"
	decisionFail       = "fail"
	decisionAsk        = "ask"
)

// writerImplementer keeps the current profile. Naming a different profile hands off the try.
const writerImplementer = roleImplementer

// The end of an implementer step whose return failed a check a fourth time, and the check that fails a commit changing a
// path outside the task's files.
const (
	endChecksFailed = "checks_failed"
	checkOwned      = "owned"
)

// statusBlocked is the status of an orchestrator's return that reached no decision.
const statusBlocked = "blocked"

// taskDone is the status of an accepted task.
const taskDone = "done"

// The keys of an orchestrator's return that its decoder reads apart: after_tasks and needs_files, and test_changes
// inside version, which the version's JSON tags cannot name.
const (
	keyAfterTasks  = "after_tasks"
	keyFiles       = "files"
	keyNeedsFiles  = "needs_files"
	keyVersion     = "version"
	keyTestChanges = "test_changes"
	keyRemeasure   = "remeasure"
)

// OrchestratorSchema describes the closed set of fields. OrchestratorCheck enforces
// which ones belong to the selected branch after provider omissions are restored.
const OrchestratorSchema = orchestratorHead + sampleProperty + orchestratorBody

// The previous schema remains in saved decisions and on in-flight steps.
const beforeRemeasureSchema = orchestratorHead + orchestratorBody

const orchestratorHead = `{
  "title": "Implementer request decision",
  "type": "object",
  "additionalProperties": false,
  "required": ["status"],
  "properties": {
    "status": {"type": "string", "enum": ["done", "blocked"]},
    "evidence": {"type": "string", "description": "Blocked only. What is missing for a decision?"},
    "decision": {"type": "string", "enum": ["rerun", "grant", "re_brief", "cannot_meet", "fail", "ask"]},
    "reason": {"type": "string", "description": "Done only. Ground the ruling and any writer choice in specific facts."},
    "writer": {"type": "string", "description": "For rerun, grant or re_brief, implementer or an offered profile."},
    "after_tasks": {"type": "array", "items": {"type": "integer"}},
`

const sampleProperty = `    "remeasure": {"type": "boolean", "description": "Rerun only. True takes another sample if the failed commit returns unchanged."},
`
const orchestratorBody = `    "version": {
      "description": "Only the changes to standing task spec. Omit for an unchanged rerun.",
      "type": "object",
      "additionalProperties": false,
      "properties": {
        "deliverable": {"type": "string"},
        "files": {"type": "array", "items": {"type": "string"}, "description": "Add on grant or re_brief."},
        "remove": {"type": "array", "items": {"type": "string"}, "description": "Drop on re_brief."},
        "test_changes": {"type": "array", "items": {"type": "string"}, "description": "Replace the list, [] clears it."},
        "gate": {"type": "string", "description": "A defined command gate."},
        "evidence": {
          "description": "Replace proof 1 on rerun or re_brief. Red checked at the task base.",
          "type": "object",
          "additionalProperties": false,
          "required": ["kind", "conclusion", "judge"],
          "properties": {
            "kind": {"type": "string", "enum": ["test", "capture", "supplied"]},
            "capture": {"type": "array", "items": {"type": "string"}},
            "limit": {"type": "integer"},
            "artifacts": {"type": "array", "items": {"type": "string"}},
            "supplied": {"type": "array", "items": {"type": "string"}},
            "conclusion": {"type": "string"},
            "judge": {"type": "string"},
            "tests": {"type": "array", "items": {"type": "string"}}
          }
        }
      }
    },
    "failure": {"type": "string", "description": "On fail or cannot_meet, the planner handoff. Lead with the cause."},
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
        "confidence": {"type": "string", "enum": ["low", "medium", "high"]},
        "catastrophe": {"type": "string",
          "description": "On ask, explain in your own words what the owner alone must decide."}
      }
    }
  }
}`

func isOrchestratorSchema(schema string) bool {
	return schema == OrchestratorSchema || schema == beforeRemeasureSchema || schema == flatOrchestratorSchema
}

// orchestratorQuestion is the question an orchestrator's ask puts to the owner.
type orchestratorQuestion struct {
	Label       string             `json:"label"`
	Text        string             `json:"text"`
	Choices     []store.EpicChoice `json:"choices"`
	Recommended string             `json:"recommended"`
	Why         string             `json:"why"`
	Confidence  string             `json:"confidence"`
	Catastrophe string             `json:"catastrophe"`
}

// orchestratorVersion is the version an orchestrator's rerun, grant or re_brief returns: the fields it changes, and the
// value of each. Changed is derived from the keys except on historical steps.
// Files adds paths and Remove drops them. Both count as one change to files.
type orchestratorVersion struct {
	Changed     []string      `json:"changed"`
	Deliverable string        `json:"deliverable"`
	Files       []string      `json:"files"`
	Remove      []string      `json:"remove"`
	TestChanges []string      `json:"-"`
	Gate        string        `json:"gate"`
	Evidence    evidence.Item `json:"evidence"`
}

// orchestratorReturn is an orchestrator step's return, as OrchestratorSchema gives it. AfterTasks and NeedsFiles are
// read apart from their keys, after_tasks and needs_files, and Version.TestChanges from its key
// (decodeOrchestratorReturn).
type orchestratorReturn struct {
	fields     map[string]json.RawMessage
	flat       bool
	Status     string               `json:"status"`
	Evidence   string               `json:"evidence"`
	Decision   string               `json:"decision"`
	Version    orchestratorVersion  `json:"version"`
	Writer     string               `json:"writer"`
	AfterTasks []int64              `json:"-"`
	Failure    string               `json:"failure"`
	NeedsFiles []string             `json:"-"`
	Question   orchestratorQuestion `json:"question"`
	Reason     string               `json:"reason"`
	Remeasure  bool                 `json:"remeasure"`
}

// decodeOrchestratorReturn decodes an orchestrator's return from raw JSON, with after_tasks and needs_files read from
// their keys when the return has them, and version's test_changes from its key. A return that is not a JSON object of
// the schema's types is an error.
func decodeOrchestratorReturn(raw []byte) (orchestratorReturn, error) {
	return readOrchestratorReturn(raw, false)
}

// readOrchestratorReturn normalizes either stored offer into one decision. Never
// select the historical interpretation from a field supplied by the model.
func readOrchestratorReturn(raw []byte, flat bool) (orchestratorReturn, error) {
	ret := orchestratorReturn{flat: flat}
	if err := json.Unmarshal(raw, &ret); err != nil {
		return orchestratorReturn{}, fmt.Errorf("orchestrator return: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return orchestratorReturn{}, fmt.Errorf("orchestrator return: %w", err)
	}
	if value, ok := fields[keyAfterTasks]; ok {
		if err := json.Unmarshal(value, &ret.AfterTasks); err != nil {
			return orchestratorReturn{}, fmt.Errorf("orchestrator return: %s: %w", keyAfterTasks, err)
		}
	}
	if value, ok := fields[keyNeedsFiles]; ok {
		if err := json.Unmarshal(value, &ret.NeedsFiles); err != nil {
			return orchestratorReturn{}, fmt.Errorf("orchestrator return: %s: %w", keyNeedsFiles, err)
		}
	}
	if value, ok := fields[keyVersion]; ok {
		if err := decodeOrchestratorVersion(value, &ret.Version, flat); err != nil {
			return orchestratorReturn{}, err
		}
	}
	ret.fields = fields
	if flat {
		ret.dropPlaceholders()
	}
	return ret, nil
}

// decodeOrchestratorVersion derives changes in stable spec order. An explicit
// empty test_changes replaces the list. Omission always leaves it alone.
func decodeOrchestratorVersion(raw json.RawMessage, version *orchestratorVersion, flat bool) error {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return fmt.Errorf("orchestrator return: %s: %w", keyVersion, err)
	}
	if value, ok := keys[keyTestChanges]; ok {
		if err := json.Unmarshal(value, &version.TestChanges); err != nil {
			return fmt.Errorf("orchestrator return: %s.%s: %w", keyVersion, keyTestChanges, err)
		}
	}
	if flat {
		return nil
	}
	if _, found := keys["changed"]; found {
		return errors.New("version.changed: omit it and supply only changed fields")
	}
	// These lists used to be required. Keep their stored JSON and decision
	// keys stable when a new return omits them (null and [] differ).
	if keys["evidence"] != nil {
		item := &version.Evidence
		item.Capture = append([]string{}, item.Capture...)
		item.Artifacts = append([]string{}, item.Artifacts...)
		item.Supplied = append([]string{}, item.Supplied...)
	}
	for _, key := range []string{"deliverable", keyFiles, keyTestChanges, "gate", "evidence"} {
		if keys[key] != nil || (key == keyFiles && keys["remove"] != nil) {
			version.Changed = append(version.Changed, key)
		}
	}
	return nil
}

// parseOrchestratorReturn reads only a settled result under the stored offer.
// A rejected round can leave a well-formed but unactionable object in Result.
func parseOrchestratorReturn(row *store.StepRow) (orchestratorReturn, bool) {
	if row.End != endDone && row.End != endReturned {
		return orchestratorReturn{}, false
	}
	ret, err := readOrchestratorReturn([]byte(row.Result), row.Schema == flatOrchestratorSchema)
	return ret, err == nil && (ret.Status == statusBlocked || (row.End == endDone && ret.Status == statusDone))
}

// Integration is how far a task of the epic is from the commit later tasks build on.
type Integration int

// The integrations of a task. Pending is an open task, or an accepted one that no ended integrate batch has composed.
// Integrated is a task an ended batch composed. Lost is a failed task, or one an ended batch left out, so no batch will
// ever compose it. A Replaced task has been split and is no longer a candidate for integration.
const (
	Pending Integration = iota
	Integrated
	Lost
	Replaced
)

// Peer is one task of the epic as an implementer's request reads it: the task, its integration, and the paths its
// change touched from its base, read for an accepted task that is pending. Composed is the commit an ended batch made of
// an integrated task, and Why is why a lost task never integrates.
type Peer struct {
	Task     store.ChangeTask
	State    Integration
	Changed  []string
	Composed string
	Why      string
}

// batchResult is the part of an integrate run's result a request reads: the tasks compose made into commits and the
// tasks it left out.
type batchResult struct {
	Composed []struct {
		Task   int64  `json:"task"`
		Commit string `json:"commit"`
	} `json:"composed"`
	LeftOut []struct {
		Task   int64  `json:"task"`
		Reason string `json:"reason"`
	} `json:"leftOut"`
}

// peersOf returns every task of epic as a Peer, in seq order, given the epic's node runs, read on host. An accepted
// task that is pending has the paths git names between its base and its revision as Changed.
func peersOf(ctx context.Context, host hostexec.Host, epic store.ChangeRow, runs []store.NodeRun) ([]Peer, error) {
	peers := make([]Peer, 0, len(epic.Tasks))
	for _, task := range epic.Tasks {
		peer := integrationOf(task, runs)
		if task.Status == taskDone && peer.State == Pending && task.Build.Revision != "" {
			changed, err := diffPaths(ctx, host, epic.Repository, task.Build.Base, task.Build.Revision)
			if err != nil {
				return nil, fmt.Errorf("changed paths of %s: %w", taskLabel(task.Seq), err)
			}
			peer.Changed = changed
		}
		peers = append(peers, peer)
	}
	return peers, nil
}

// integrationOf returns task as a Peer with its integration and no changed paths. A failed task is lost, and so is a
// task that ended as a gap. A task an ended integrate run claimed is integrated when the run composed it, and lost when
// the run left it out. Split tasks have replacements. Every other task is pending.
func integrationOf(task store.ChangeTask, runs []store.NodeRun) Peer {
	peer := Peer{Task: task, State: Pending}
	if task.Status == store.TaskSplit {
		peer.State = Replaced
		return peer
	}
	if task.Status == taskFailed {
		peer.State, peer.Why = Lost, "failed"
		return peer
	}
	if task.Status == store.TaskGap {
		peer.State, peer.Why = Lost, "ended as a gap"
		return peer
	}
	if task.Batch == "" {
		return peer
	}
	i := slices.IndexFunc(runs, func(run store.NodeRun) bool { return run.Path == task.Batch })
	if i < 0 || runs[i].State != store.NodeEnded {
		return peer
	}
	var result batchResult
	if err := json.Unmarshal([]byte(runs[i].Result), &result); err != nil {
		peer.State, peer.Why = Lost, "was claimed by a batch whose result does not decode"
		return peer
	}
	for _, composed := range result.Composed {
		if composed.Task == task.Seq {
			peer.State, peer.Composed = Integrated, composed.Commit
			return peer
		}
	}
	peer.State, peer.Why = Lost, "was left out of its batch"
	for _, left := range result.LeftOut {
		if left.Task == task.Seq {
			peer.Why += ": " + left.Reason
		}
	}
	return peer
}

// diffPaths returns the paths that differ between from and to in repo on host.
func diffPaths(ctx context.Context, host hostexec.Host, repo, from, to string) ([]string, error) {
	out, err := runGit(ctx, host, repo, "diff", "--name-only", "--no-renames", from, to)
	if err != nil {
		return nil, err
	}
	return splitLines(out), nil
}

// splitLines returns the non-empty lines of out.
func splitLines(out string) []string {
	var lines []string
	for line := range strings.SplitSeq(out, "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// peerOf returns the peer with seq among peers, and false when there is none.
func peerOf(peers []Peer, seq int64) (Peer, bool) {
	i := slices.IndexFunc(peers, func(peer Peer) bool { return peer.Task.Seq == seq })
	if i < 0 {
		return Peer{}, false
	}
	return peers[i], true
}

// AfterSeqs returns the seqs of the tasks a build's After names, in order. A part that is not a number names no task.
func AfterSeqs(after string) []int64 {
	var seqs []int64
	for part := range strings.SplitSeq(after, ",") {
		if seq, err := strconv.ParseInt(part, 10, 64); err == nil {
			seqs = append(seqs, seq)
		}
	}
	return seqs
}

// afterText returns seqs as a build's After stores them: their decimals joined with commas.
func afterText(seqs []int64) string {
	parts := make([]string, 0, len(seqs))
	for _, seq := range seqs {
		parts = append(parts, decimal(seq))
	}
	return strings.Join(parts, ",")
}

// Waiting reports whether task is open with its build held waiting on other tasks, which an integrate walk does not
// wait for.
func Waiting(task store.ChangeTask) bool {
	return task.Status == taskOpen && task.Build.Held == HeldWaiting
}

// peerSplits follows only recorded replacements of retired tasks in this change.
// A missing parent stays missing even if a peer names it as its origin.
func peerSplits(peers []Peer) store.TaskSplits {
	splits := make(store.TaskSplits)
	for i := range peers {
		task := &peers[i].Task
		if task.Status == store.TaskSplit {
			splits[task.Seq] = nil
		}
	}
	for i := range peers {
		task := &peers[i].Task
		if _, split := splits[task.SplitFrom]; split {
			splits[task.SplitFrom] = append(splits[task.SplitFrom], task.Seq)
		}
	}
	return splits
}

// A pending handoff waits for every still-pending member, including completed contributions.
func pendingGroup(peers []Peer, peer Peer) []int64 {
	group := peer.Task.IntegrationGroup
	if group == 0 || peer.State != Pending {
		return nil
	}
	var members []int64
	for _, other := range peers {
		if other.State == Pending && other.Task.IntegrationGroup == group && other.Task.Status != store.TaskSplit {
			members = append(members, other.Task.Seq)
		}
	}
	return members
}

// waitsOn reports whether the task with seq among peers waits now, directly or through the tasks it waits for, on
// target. A task waits for the tasks its after names while it waits, and an open task depends on the tasks its
// depends_on names whether or not it waits; both count, so a task that depends on target through depends_on is waited
// on as one that waits through after_tasks is.
func waitsOn(peers []Peer, splits store.TaskSplits, seq, target int64) bool {
	seen := map[int64]bool{}
	queue := []int64{seq}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if seen[current] {
			continue
		}
		seen[current] = true
		peer, ok := peerOf(peers, current)
		if !ok {
			continue
		}
		var next []int64
		if Waiting(peer.Task) {
			next = AfterSeqs(peer.Task.Build.After)
		}
		next = append(next, pendingGroup(peers, peer)...)
		if peer.Task.Status == taskOpen {
			next = append(next, peer.Task.DependsOn...)
		}
		for _, n := range splits.Resolve(next) {
			if n == target {
				return true
			}
			queue = append(queue, n)
		}
	}
	return false
}

// unitOf names the unit an open task's build is on, with its hold when it has one, and `not started` before red.
func unitOf(task store.ChangeTask) string {
	unit := task.Build.Stage
	if unit == "" {
		unit = "not started"
	}
	if task.Build.Held != "" {
		unit += ", " + task.Build.Held
	}
	return unit
}

// OrchestratorCheck returns the return check of an orchestrator step deciding a request or a failed try of task, with
// peers the epic's tasks when the step started: the shape of the return, then, for a rerun or a grant, the state it
// names. A value that does not decode is refused with its decode error.
func OrchestratorCheck(
	task store.ChangeTask,
	peers []Peer,
	profiles roles.File,
) func(context.Context, json.RawMessage) []string {
	return orchestratorCheck(task, peers, profiles, nil, store.ChangeRow{}, false)
}

// Start and readoption also resolve executable references at the Change base.
func orchestratorCheck(
	task store.ChangeTask, peers []Peer, profiles roles.File, host hostexec.Host, epic store.ChangeRow, flat bool,
) func(context.Context, json.RawMessage) []string {
	return func(ctx context.Context, value json.RawMessage) []string {
		ret, err := readOrchestratorReturn(value, flat)
		if err != nil {
			return []string{err.Error()}
		}
		if refusals := shapeRefusals(ret, profiles); len(refusals) > 0 {
			return refusals
		}
		refusals := stateRefusals(ret, task, peers)
		if !flat && host != nil && len(refusals) == 0 {
			return ret.Version.referenceRefusals(ctx, host, epic, profiles)
		}
		return refusals
	}
}

func (v orchestratorVersion) referenceRefusals(
	ctx context.Context, host hostexec.Host, epic store.ChangeRow, profiles roles.File,
) []string {
	var refusals []string
	if v.Gate != "" {
		gate, err := ResolveGate(ctx, host, epic, v.Gate)
		switch {
		case err != nil:
			refusals = append(refusals, "version.gate: "+err.Error())
		case gate.Agent != "":
			refusals = append(refusals, "version.gate: choose a command gate, not an agent gate")
		}
	}
	if v.Evidence.Judge != "" {
		if _, err := profiles.Get(v.Evidence.Judge); err != nil {
			refusals = append(refusals, "version.evidence.judge: "+err.Error())
		}
	}
	return refusals
}

// shapeRefusals checks presence as well as values after the step schema has
// checked types. A false remeasure asks for no action on any branch.
func shapeRefusals(ret orchestratorReturn, profiles roles.File) []string {
	if ret.Status == statusBlocked {
		refusals := ret.unused(
			"decision", "reason", "writer", keyVersion, keyAfterTasks, "failure", keyNeedsFiles, "question",
		)
		if ret.Remeasure {
			refusals = append(refusals, ret.unused(keyRemeasure)...)
		}
		return append(refusals, nonEmpty("evidence", ret.Evidence)...)
	}
	if ret.Status != statusDone {
		return []string{"status: choose done or blocked"}
	}
	refusals := nonEmpty("reason", ret.Reason)
	refusals = append(refusals, ret.unused("evidence")...)
	if ret.Remeasure && ret.Decision != decisionRerun {
		refusals = append(refusals, ret.unused(keyRemeasure)...)
	}
	switch ret.Decision {
	case decisionRerun, decisionGrant, decisionReBrief:
		refusals = append(refusals, writerShape(profiles, ret.Writer)...)
		refusals = append(refusals, ret.versionRefusals()...)
		refusals = append(refusals, ret.unused("failure", keyNeedsFiles, "question")...)
	case decisionFail, decisionCannotMeet:
		refusals = append(refusals, nonEmpty("failure", ret.Failure)...)
		refusals = append(refusals, ret.unused(keyVersion, "writer", keyAfterTasks, "question")...)
		if !ret.flat {
			refusals = append(refusals, replacementFiles(ret.NeedsFiles)...)
		}
	case decisionAsk:
		refusals = append(refusals, ret.askShape()...)
		refusals = append(refusals, ret.unused(keyVersion, "writer", keyAfterTasks, "failure", keyNeedsFiles)...)
	default:
		refusals = append(refusals, "decision: empty on a done return")
	}
	return refusals
}

func replacementFiles(files []string) []string {
	var refusals []string
	for i, file := range files {
		if reason := evidence.FileRefusal(file); reason != "" {
			refusals = append(refusals, fmt.Sprintf("needs_files[%d]: %s", i, reason))
		} else if slices.Contains(files[:i], file) {
			refusals = append(refusals, fmt.Sprintf("needs_files[%d]: named twice", i))
		}
	}
	return refusals
}

// writerShape rejects unknown profiles and roles that cannot write.
func writerShape(profiles roles.File, writer string) []string {
	if strings.TrimSpace(writer) == "" {
		return []string{"writer: choose implementer or an offered profile"}
	}
	if writer != writerImplementer {
		if _, err := profiles.Writer(writer); err != nil {
			return []string{"writer: " + err.Error()}
		}
	}
	return nil
}

// handoff distinguishes a change of writer from naming the current profile again.
func (ret orchestratorReturn) handoff(task store.ChangeTask) bool {
	return ret.Writer != "" && ret.Writer != writerImplementer && ret.Writer != task.Writer
}

func (ret orchestratorReturn) versionRefusals() []string {
	v := ret.Version
	var refusals []string
	if ret.flat {
		refusals = v.flatRefusals()
	} else if ret.fields[keyVersion] != nil {
		switch {
		case len(v.Changed) == 0:
			return []string{"version: omit when unchanged"}
		case ret.Decision != decisionGrant && v.Files != nil && len(v.Files) == 0:
			return []string{"version.files: empty, omit when adding no files"}
		case v.Remove != nil && len(v.Remove) == 0:
			return []string{"version.remove: empty, omit when removing no files"}
		}
	}
	for i, file := range v.Remove {
		switch {
		case slices.Index(v.Remove, file) < i:
			refusals = append(refusals, fmt.Sprintf("version.remove[%d]: %s is named twice", i, file))
		case slices.Contains(v.Files, file):
			refusals = append(refusals, fmt.Sprintf("version.remove[%d]: %s is also in version.files", i, file))
		}
	}
	return append(refusals, namedShape(ret.Decision, v)...)
}

// namedShape returns the refusals of the fields a version names: a blank deliverable or gate, a grant that names no
// file or names none to add, a grant that names evidence, a rerun that names files, and a named evidence item
// (evidenceShape).
func namedShape(decision string, version orchestratorVersion) []string {
	var refusals []string
	if slices.Contains(version.Changed, "deliverable") {
		refusals = append(refusals, nonEmpty("version.deliverable", version.Deliverable)...)
	}
	if slices.Contains(version.Changed, "gate") {
		refusals = append(refusals, nonEmpty("version.gate", version.Gate)...)
	}
	if slices.Contains(version.Changed, "evidence") {
		refusals = append(refusals, evidenceShape(version.Evidence)...)
		if decision == decisionGrant {
			refusals = append(refusals, "version.evidence: not changed on a grant")
		}
	}
	switch {
	case decision == decisionGrant && !slices.Contains(version.Changed, keyFiles):
		refusals = append(refusals, "version.files: required on a grant")
	case decision == decisionGrant && len(version.Files) == 0:
		refusals = append(refusals, "version.files: empty on a grant")
	case decision == decisionGrant && len(version.Remove) > 0:
		refusals = append(refusals, "version.remove: not empty on a grant")
	case decision == decisionRerun && slices.Contains(version.Changed, keyFiles):
		refusals = append(refusals, "version.files: use grant or re_brief to change files")
	}
	return refusals
}

// evidenceShape returns the refusals of an evidence item a version names: each line evidence.CheckTask gives it, under
// version.evidence, and a closure kind, which only a task's own evidence in a correction round may have.
func evidenceShape(item evidence.Item) []string {
	var refusals []string
	for _, line := range evidence.CheckTask(item) {
		refusals = append(refusals, "version.evidence."+line)
	}
	if item.Kind == evidence.KindClosure {
		refusals = append(refusals, "version.evidence.kind: closure is not a kind a version sets")
	}
	return refusals
}

// askShape requires an explanation of the owner's call and validates the question and choices.
func (ret orchestratorReturn) askShape() []string {
	question := ret.Question
	// The store checks for empty strings. Validate the visible content of
	// new questions too, without rewriting the owner's choices or their IDs.
	if !ret.flat {
		question.Text = strings.TrimSpace(question.Text)
		question.Why = strings.TrimSpace(question.Why)
		question.Choices = slices.Clone(question.Choices)
		for i, choice := range question.Choices {
			question.Choices[i].Does = strings.TrimSpace(choice.Does)
			if strings.TrimSpace(choice.ID) == "" {
				question.Choices[i].ID = ""
			}
		}
	}
	refusals := nonEmpty("question.catastrophe", question.Catastrophe)
	for _, line := range store.QuestionRefusals(store.EpicQuestionInput{
		Label: question.Label, Text: question.Text, Choices: question.Choices, Recommended: question.Recommended,
		Why: question.Why, Confidence: question.Confidence,
	}) {
		refusals = append(refusals, "question."+line)
	}
	return refusals
}

// nonEmpty returns the refusal of field when text is blank.
func nonEmpty(field, text string) []string {
	if strings.TrimSpace(text) == "" {
		return []string{field + ": empty"}
	}
	return nil
}

func (ret orchestratorReturn) unused(names ...string) []string {
	branch := ret.Decision
	if ret.Status == statusBlocked {
		branch = statusBlocked
	}
	var refusals []string
	for _, name := range names {
		if ret.fields[name] != nil {
			refusals = append(refusals, fmt.Sprintf("%s: omit on %s", name, branch))
		}
	}
	return refusals
}

// stateRefusals returns the refusals of a rerun, grant or re_brief against the epic's tasks: an after_tasks entry that is
// this task, no task of the epic, a task that is neither open nor accepted and pending, a task that waits on this one
// (after_tasks and depends_on both count, directly or through another task), or a task named twice; a file of
// version.files that evidence.FileRefusal refuses, that is already the task's, or that is named twice, a file another
// task holds being granted at once; a file of version.remove that is not one of the task's; and a test change that is
// none of the files the task has once the version removes and adds its files. Any other decision has none. An
// after_tasks entry that is integrated is not refused, since the wait for it is already over.
func stateRefusals(ret orchestratorReturn, task store.ChangeTask, peers []Peer) []string {
	if !slices.Contains([]string{decisionRerun, decisionGrant, decisionReBrief}, ret.Decision) {
		return nil
	}
	var refusals []string
	splits := peerSplits(peers)
	for i, seq := range ret.AfterTasks {
		if reason := afterRefusal(seq, task.Seq, peers, splits, ret.AfterTasks[:i]); reason != "" {
			refusals = append(refusals, fmt.Sprintf("after_tasks[%d]: %s", i, reason))
		}
	}
	for i, file := range ret.Version.Remove {
		if !slices.Contains(task.Files, file) {
			refusals = append(refusals, fmt.Sprintf("version.remove[%d]: not one of the task's files", i))
		}
	}
	files := ret.Version.Files
	for i, file := range files {
		if reason := grantRefusal(file, task, files[:i]); reason != "" {
			refusals = append(refusals, fmt.Sprintf("version.files[%d]: %s", i, reason))
		}
	}
	kept := filesLeft(task, ret.Version.Remove)
	if len(kept)+len(files) == 0 {
		refusals = append(refusals, "version.remove: the task would be left no files")
	}
	return append(refusals, ret.testChangeRefusals(task, slices.Concat(kept, files))...)
}

// Removing a test also affects the inherited test_changes, unless this version
// replaces that list. The flat offer checked only explicit replacements.
func (ret orchestratorReturn) testChangeRefusals(task store.ChangeTask, whole []string) []string {
	var refusals []string
	tests := ret.Version.TestChanges
	if !ret.flat && len(ret.Version.Remove) > 0 && !slices.Contains(ret.Version.Changed, keyTestChanges) {
		tests = task.TestChanges
	}
	for i, file := range tests {
		switch {
		case !slices.Contains(whole, file):
			refusals = append(refusals, fmt.Sprintf("version.test_changes[%d]: not one of the task's files", i))
		case !ret.flat && slices.Contains(tests[:i], file):
			refusals = append(refusals, fmt.Sprintf("version.test_changes[%d]: named twice", i))
		}
	}
	return refusals
}

// afterRefusal returns why task self may not wait for task seq, given the entries before it, or "" when it may. An
// integrated task may be waited for: its change is already in the stored base.
func afterRefusal(seq, self int64, peers []Peer, splits store.TaskSplits, before []int64) string {
	label := taskLabel(seq)
	peer, ok := peerOf(peers, seq)
	switch {
	case seq == self:
		return label + " is this task"
	case !ok:
		return label + " is not a task of this epic"
	case slices.Contains(before, seq):
		return label + " is named twice"
	case peer.Task.Status == store.TaskSplit:
		return label + " was split. Name the descendants this task needs"
	case peer.State == Integrated:
		return ""
	case peer.State != Pending:
		return label + " is neither open nor accepted and waiting to be integrated"
	case waitsOn(peers, splits, seq, self):
		return label + " waits on this task"
	}
	return ""
}

// filesLeft returns the files task owns that remain once the files in remove are dropped, in order.
func filesLeft(task store.ChangeTask, remove []string) []string {
	return slices.DeleteFunc(slices.Clone(task.Files), func(file string) bool { return slices.Contains(remove, file) })
}

// grantRefusal returns why file may not be granted to task, given the files before it, or "" when it may: a path
// evidence.FileRefusal refuses, a file that is already the task's, or a file named twice. A file another task holds is
// granted at once, as a free file is, so it is not refused here.
func grantRefusal(file string, task store.ChangeTask, before []string) string {
	if slices.Contains(before, file) {
		return file + " is named twice"
	}
	if reason := evidence.FileRefusal(file); reason != "" {
		return file + " is refused: " + reason
	}
	if slices.Contains(task.Files, file) {
		return file + " is already one of the task's files"
	}
	return ""
}

// request returns the action for an implementer step that ended in a request orreryd cannot settle by rule: the build
// moves to orchestrate, keeping the implementer's step as its step so the orchestrator decides that step's end, however
// many decisions the task has had. The try the request is in stays open.
func request(view View) Action {
	build := view.Task.Build
	build.Stage = StageOrchestrate
	build.Step = view.Step.ID
	build.NoVerdicts = ""
	return Action{Kind: ActMove, Next: build}
}

// returnedFail preserves the request as the retry cause. Older dispatches
// could carry both a summary and a question, even on a done return.
func returnedFail(step *store.StepRow, ret implementerReturn) Action {
	detail := ret.Reason
	if ret.Summary != "" {
		detail = ret.Summary
		if ret.Question != "" {
			detail += "; question: " + ret.Question
		}
	} else if ret.Question != "" {
		detail = ret.Question
	}
	return Action{Kind: ActFail, Reason: fmt.Sprintf("returned %s: %s", step.Status, detail)}
}

// onlyOwnedFailed reports whether the last round of step's checks failed the owned check and no other.
func onlyOwnedFailed(step *store.StepRow) bool {
	last := -1
	for _, check := range step.Checks {
		last = max(last, check.Round)
	}
	var failed []string
	for _, check := range step.Checks {
		if check.Round == last && !check.OK {
			failed = append(failed, check.Name)
		}
	}
	return len(failed) == 1 && failed[0] == checkOwned
}

// requestFallback returns the failure the implementer step an orchestrate unit decides carries: a returned end fails
// the try as returnedFail gives, an escalated step, ended or still held by its escalation, fails it as `escalated:
// <evidence>`, carrying the watch evidence escalationOf gives, and a checks_failed end fails it as spend gives. A
// decision's record, its refused files and an orchestrator park name the request by it (requestText, requestRefusals).
// It is carried out only for a step that is not read, which ends the try, since no orchestrator can decide a request it
// cannot read.
func requestFallback(view View) Action {
	step := view.Returned
	if step == nil {
		return Action{
			Kind:   ActFail,
			Reason: "orchestrate: the implementer's step " + view.Task.Build.Step + " is not stored",
		}
	}
	if step.End == endChecksFailed {
		return spend(view, endText(step))
	}
	if escalated(step) {
		return Action{Kind: ActFail, Reason: "escalated: " + escalationOf(step)}
	}
	ret, _ := parseImplementerReturn(step.Result)
	return returnedFail(step, ret)
}

// endedTry reports whether the orchestrate unit of task decides a failed try rather than a request: the try the build is
// on has its outcome stored, a failure that ended it (EndTry), and the build's Failure is that failure. A request's try is
// still open, since its implementer's stop ends nothing.
func endedTry(task store.ChangeTask) bool {
	_, ended := failedTry(task)
	return ended
}

// fallbackOf returns the failure a decision on view answers: the request's failure (requestFallback) for a request, and
// the failed try's failure, the build's Failure, for a failed try.
func fallbackOf(view View) Action {
	if endedTry(view.Task) {
		return Action{Kind: ActFail, Reason: view.Task.Build.Failure}
	}
	return requestFallback(view)
}

// decideOrchestrate handles an outstanding request or an unresolved failure.
// Its orchestrator starts under the unit's derived id, which counts the decisions made. A stopped step holds
// the build, a step the engine ended on a restart reruns, and a step the engine ended failed for a fault it names
// reruns free (stepFault). A done return with status done is carried out (carry), and a blocked return hands the decision to the
// planner (blockedPark). Any other end, a return that does not decode among them, decided nothing, which ends no try:
// the orchestrator runs again, or the task parks for the planner when the end repeats (orchestratorRerun). A build that
// names an implementer step decides that request, and a try that ended in a failure is decided as a failed try (endedTry). A
// request whose implementer step is not stored is settled by requestFallback. A request its escalation holds is ended
// first, as an escalated end is, by every decision but a resume (endHeld).
func decideOrchestrate(view View) Action {
	build := view.Task.Build
	step := view.Step
	if step == nil {
		if unitStopped(view) {
			return Action{Kind: ActNone}
		}
		return Action{
			Kind: ActStartStep, Unit: StageOrchestrate,
			ID: StepID(
				unitScope(view.Epic, view.Task),
				view.Task.Seq,
				StageOrchestrate,
				build.Attempt,
				build.Rerun,
				build.Decisions,
				0,
			),
		}
	}
	if action, settled := commonEnd(view, step); settled {
		return action
	}
	if !endedTry(view.Task) && view.Returned == nil {
		return requestFallback(view)
	}
	if ret, ok := parseOrchestratorReturn(step); ok {
		if ret.Status == statusBlocked {
			return endHeld(view, blockedPark(view, ret))
		}
		return endHeld(view, carry(view, ret, fallbackOf(view)))
	}
	return endHeld(view, orchestratorRerun(view, step.End, nil, nil))
}

// endHeld returns action with the implementer step its request holds by an escalation named as EndStep, so the step is
// ended first with Steps.EndEscalated, when view's request is held and action decides it otherwise than by a resume
// (ActResumeHeld). The decision then goes on as it would on an escalated end. A request that is not held, and an
// action that resumes it, are returned as they are.
func endHeld(view View, action Action) Action {
	if action.Kind == ActResumeHeld || !escalationHeld(view.Returned) {
		return action
	}
	action.EndStep = view.Returned.ID
	return action
}

// escalationHeld reports whether step is held by an escalation: its watch holds its turn, so it has no end, and its row
// keeps the watch evidence the hold was made on (StepRow.LoopEscalated). A nil step is not held.
func escalationHeld(step *store.StepRow) bool {
	return step != nil && step.End == "" && step.LoopEscalated != ""
}

// escalated reports whether step was stopped by an escalation, held by it or ended escalated (EndEscalated).
func escalated(step *store.StepRow) bool {
	return escalationHeld(step) || step.End == enginehost.EndEscalated
}

// escalationOf returns the watch evidence of the escalation step was stopped by: the evidence its hold keeps while it
// is held, or its reason once it ended escalated. It is "" for a step with no escalation.
func escalationOf(step *store.StepRow) string {
	switch {
	case escalationHeld(step):
		return step.LoopEscalated
	case step.End == enginehost.EndEscalated:
		return step.Reason
	}
	return ""
}

// orchestratorRefused is the end an orchestrator's no-decision key names for a decision orreryd refused when it carried
// it out.
const orchestratorRefused = "refused"

// orchestratorRerun returns the action for the orchestrator step of view, which decided nothing orreryd can carry out:
// it ended end with no decision to act on, or its decision was refused when it was carried out, with refusals: the
// state changed while it ran, or the store refused its question. The request or failed try stays undecided and no try
// is ended: the orchestrator runs again under the unit's next rerun, with the state as it is then in its prompt
// (noVerdictRerun). One that ends as an orchestrator of the same request did before it, on the same state, by its key
// (orchestratorNoDecisionKey), is no progress: the task parks for the planner with that fact (noDecisionPark). classes
// are what the key holds of the refusals: the refusals themselves when orreryd wrote them from the state, and the
// refusal's class when its text may quote the orchestrator, as a refused question's does.
func orchestratorRerun(view View, end string, refusals, classes []string) Action {
	action, earlier, again := noVerdictRerun(view, view.Step.ID, orchestratorNoDecisionKey(view, end, classes))
	if again {
		return action
	}
	return noDecisionPark(view, earlier, end, refusals)
}

// orchestratorNoDecisionKey returns the key of an orchestrator end of view that decided nothing (noVerdictKey): what
// the orchestrator decided on, the request or failed try (requestOf) and the tree it ran against (decisionTree), with
// the classes of a refused decision's refusals (see orchestratorRerun), and how it ended, the step's end or
// orchestratorRefused. The step's reason is left out: for a watchdog's end, as for a model's return, it is wording that
// differs on every try.
func orchestratorNoDecisionKey(view View, end string, refusals []string) string {
	if len(refusals) > 0 {
		end = orchestratorRefused
	}
	return noVerdictKey(view, StageOrchestrate, struct {
		Request  requestFacts `json:"request"`
		Tree     string       `json:"tree"`
		Refusals []string     `json:"refusals"`
	}{Request: requestOf(view), Tree: decisionTree(view), Refusals: refusals}, end)
}

// noDecisionPark returns the action for the orchestrator step of view that decided nothing, ending end or with its
// decision refused for refusals, as earlier, an orchestrator step of the same request did on the same state: the build
// holds parked and the epic parks for the planner, with that fact and the request. No try is ended. The park's release
// clears the unit's no verdicts, so the planner's retry_task naming the task runs the orchestrator again.
func noDecisionPark(view View, earlier, end string, refusals []string) Action {
	next := view.Task.Build
	next.Held = HeldParked
	what := fmt.Sprintf("ended %s with no decision to carry out", end)
	if reason := strings.TrimSpace(view.Step.Reason); reason != "" {
		what += " (" + reason + ")"
	}
	if len(refusals) > 0 {
		what = "returned a decision orreryd refused when it carried it out: " + strings.Join(refusals, "; ")
	}
	label := taskLabel(view.Task.Seq)
	return Action{Kind: ActPark, Next: next, Reason: fmt.Sprintf(
		"%s orchestrator %s %s, as %s did on the same request and state, so the request is undecided, orreryd does "+
			"not run the orchestrator again until the park is retried, and no try was ended; retry_task %s runs the "+
			"orchestrator again, and fail_task ends the task as a gap. The request: %s",
		label, view.Step.ID, what, earlier, label, requestText(view),
	)}
}

// blockedPark returns the action for an orchestrator's blocked return, ret, which reached no decision because its prompt
// lacks something a decision needs: the build holds parked and the epic parks for the planner, with what the
// orchestrator lacks and the request it could not decide. No try is ended. The planner answers in its decisions, which
// the orchestrator's next prompt holds: its retry_task naming the task ends the hold and the orchestrator runs again,
// and its fail_task ends the task as a gap. The park's release clears the decisions carried out, so the planner's
// answer counts as a change.
func blockedPark(view View, ret orchestratorReturn) Action {
	next := view.Task.Build
	next.Held = HeldParked
	label := taskLabel(view.Task.Seq)
	return Action{Kind: ActPark, Next: next, Reason: fmt.Sprintf(
		"%s orchestrator %s returned blocked, so the implementer's request is undecided and no try was ended; "+
			"retry_task %s runs the orchestrator again with this turn's decisions in its prompt, and fail_task ends "+
			"the task as a gap. It lacks: %s. The request: %s",
		label, view.Step.ID, label, strings.TrimSpace(ret.Evidence), requestText(view),
	)}
}

// repeatPark returns the action for a rerun, grant or re-brief, ret, whose key is the key of earlier, a decision orreryd
// carried out on the task since the build last parked or asked (decisionKey, TaskBuild.Decided): carried out, it would
// send the implementer back under the same spec at the same tree, after the same request, as that decision did. It is
// not carried out: the build holds parked and the epic parks for the planner, with that fact. No try is ended and no
// decision is counted. The park's release clears the decisions carried out, so once the planner's retry_task naming the
// task runs the orchestrator again, its decision is carried out even when it repeats.
func repeatPark(view View, ret orchestratorReturn, earlier string) Action {
	next := view.Task.Build
	next.Held = HeldParked
	commit := "the same tree " + decisionTree(view)
	label := taskLabel(view.Task.Seq)
	return Action{Kind: ActPark, Next: next, Reason: fmt.Sprintf(
		"%s orchestrator %s returned %s on the same state as %s, the %s orreryd carried out since the task last "+
			"parked, so it was not carried out: the implementer would run again under the same spec, at %s, after "+
			"the same request. retry_task %s runs the orchestrator again with this turn's decisions in its prompt and "+
			"carries out its decision even when it repeats, and fail_task ends the task as a gap. The request: %s",
		label, view.Step.ID, ret.Decision, earlier, ret.Decision, commit, label, requestText(view),
	)}
}

// requestText returns the request an orchestrate unit decides, or the failure of its failed try, as its fallback gives it.
func requestText(view View) string {
	return fallbackText(fallbackOf(view))
}

// handOffText returns the reason a fail or cannot_meet decision of view hands the task to the planner with: the
// decision, the failure it names, and what the planner can do next. The task parks with it, and the build holds parked.
func handOffText(view View, ret orchestratorReturn) string {
	label := taskLabel(view.Task.Seq)
	return fmt.Sprintf(
		"%s orchestrator %s decided %s, which ends the task's try and hands the task to the planner: retry_task %s runs "+
			"the orchestrator again with this decision in its prompt, and fail_task ends the task as a gap. The failure: %s",
		label,
		view.Step.ID,
		ret.Decision,
		label,
		ret.Failure,
	)
}

// decisionTree returns the tree a decision on view is judged at: the tree the HEAD of the implementer's worktree holds
// for a request, and the tree its failed try ran against for a failed try (triedTree).
func decisionTree(view View) string {
	if endedTry(view.Task) {
		return triedTree(view.Task)
	}
	return view.Tree
}

// triedTree returns the tree the current try of task ran against, as its outcome stores it, or the build's revision when
// the outcome stores none.
func triedTree(task store.ChangeTask) string {
	rung := store.RungOf(task.Build)
	for _, stored := range task.Rungs {
		if stored.Rung == rung && stored.Tree != "" {
			return stored.Tree
		}
	}
	return task.Build.Revision
}

// decisionKey returns the key of a rerun, grant or re-brief, ret, carried out on the task of view: the sha256, in hex, of
// the decision, the spec the implementer runs under once ret's version is applied (its deliverable, files, test changes,
// gate and evidence item), the tasks it waits for, the tree it is judged at (decisionTree), and the request or failed try
// it answers (requestOf). The try's number is left out, so a decision that repeats at the same tree on a later try is the
// same decision. Two decisions with one key send the implementer back exactly alike.
func decisionKey(view View, ret orchestratorReturn) string {
	task, version := view.Task, ret.Version
	spec := struct {
		Writer      string        `json:"writer,omitempty"`
		Decision    string        `json:"decision"`
		Deliverable string        `json:"deliverable"`
		Files       []string      `json:"files"`
		TestChanges []string      `json:"testChanges"`
		Gate        string        `json:"gate"`
		Evidence    evidence.Item `json:"evidence"`
		After       []int64       `json:"after"`
		Tree        string        `json:"tree"`
		Request     requestFacts  `json:"request"`
		Remeasure   bool          `json:"remeasure,omitempty"`
	}{
		Writer:      task.Writer,
		Decision:    ret.Decision,
		Remeasure:   ret.Remeasure,
		Deliverable: task.Deliverable,
		Files: slices.Concat(filesLeft(task, version.Remove),
			version.Files),
		TestChanges: task.TestChanges,
		Gate:        task.Gate,
		Evidence:    task.Evidence,
		// The historical decision key always encoded an empty wait as [].
		After:   append([]int64{}, ret.AfterTasks...),
		Tree:    decisionTree(view),
		Request: requestOf(view),
	}
	if ret.handoff(task) {
		spec.Writer = ret.Writer
	}
	if slices.Contains(version.Changed, "deliverable") {
		spec.Deliverable = version.Deliverable
	}
	if slices.Contains(version.Changed, "test_changes") {
		spec.TestChanges = version.TestChanges
	}
	if slices.Contains(version.Changed, "gate") {
		spec.Gate = version.Gate
	}
	if slices.Contains(version.Changed, "evidence") {
		spec.Evidence = version.Evidence
	}
	return keyOf(spec)
}

// requestFacts is what a key holds of the request an orchestrate unit decides: the implementer step's end and status,
// the files its return declares beyond its owned list, and the name of each check that failed in its last round. A
// failed try is named by the facts of its failure that a key holds (triedFacts), which are how it moved the task, its
// gate and its assertion. A check's detail is left out: a gate's names the pool members it held and a schema or return
// check's quotes values the model chose, and the tree in the key already says whether the work changed. The step's
// reason is left out: for a checks_failed end it numbers the rounds, which differ between two runs that end alike, and
// the return's summary is the implementer's wording.
// A step its escalation holds has the end escalated, as it has once ended, so its key is the same when the hold ends.
type requestFacts struct {
	End      string   `json:"end"`
	Status   string   `json:"status"`
	Declared []string `json:"declared"`
	Failed   []string `json:"failed"`
	Try      string   `json:"try,omitempty"`
}

// requestOf returns the facts of the request of view's orchestrate unit, none when its implementer step is not read.
func requestOf(view View) requestFacts {
	step := view.Returned
	if step == nil {
		if endedTry(view.Task) {
			return requestFacts{Try: triedFacts(view.Task)}
		}
		return requestFacts{}
	}
	implementer, _ := parseImplementerReturn(step.Result)
	last := -1
	for _, check := range step.Checks {
		last = max(last, check.Round)
	}
	var failed []string
	for _, check := range step.Checks {
		if check.Round == last && !check.OK {
			failed = append(failed, check.Name)
		}
	}
	end := step.End
	if escalationHeld(step) {
		end = enginehost.EndEscalated
	}
	return requestFacts{
		End: end, Status: step.Status, Declared: declaredPaths(implementer.DeclaredFiles), Failed: failed,
	}
}

// declaredPaths returns the path of each of files, in order.
func declaredPaths(files []store.DeclaredFile) []string {
	paths := make([]string, 0, len(files))
	for _, file := range files {
		paths = append(paths, file.Path)
	}
	return paths
}

// triedFacts returns the facts of the failed try of task that a key holds: how its failure moved the task, and the gate
// and assertion it named, but not its cause, whose wording differs on every try.
func triedFacts(task store.ChangeTask) string {
	rung := store.RungOf(task.Build)
	for _, stored := range task.Rungs {
		if stored.Rung == rung {
			return strings.Join([]string{stored.MovedBy, stored.Gate, stored.Assertion}, "; ")
		}
	}
	return ""
}

// keyOf returns the sha256, in hex, of value encoded as JSON. A value that does not encode keys as its Go syntax.
func keyOf(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		data = fmt.Appendf(nil, "%#v", value)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// carry returns the action that carries out ret, an orchestrator's done return, on the task of view. The state its
// rerun, grant or re_brief names is checked again against the peers now, and a refusal decides nothing: the
// orchestrator runs again on the state as it is, or the task parks when the refusal repeats (orchestratorRerun). A
// rerun, grant or re_brief whose key is the key of any decision orreryd carried out on the task since the build last
// parked or asked (TaskBuild.Decided) is not carried out: it would send the implementer back as that one did, so the
// request goes to the planner (repeatPark), whichever earlier decision it repeats. Every decision carried out counts one
// more decision on the build and records an epic decision (recordedText). On a request, a rerun, grant or re_brief moves
// the build to implement at its next rerun, with no step, keeping its try, its key added to the decisions carried out,
// and the failure fallbackText gives, which on a needs_context request also says what the version granted (grantedText),
// held waiting when it names tasks to wait for, and stores the version it returns (versionInput) (ActDecide). On a failed
// try, the same decision starts the try after it (ActTry): the try's kind is the writer's, and the build is the one
// ClimbedBuild gives, with the decisions and the keys kept. When a request changes writer, the same
// ActTry ends the implementer's open try first, with the failure fallbackText gives as its cause (Reason), and the
// orchestrator's try starts in the same worktree with its work kept (nextTry). A rerun, grant or re_brief of a
// needs_context request refuses the files it declared that the task does not own and the version does not add
// (requestRefusals), and the decision records them. A rerun that changes the evidence moves the build to red at that
// rerun, or at the try it starts, so the new evidence is judged at the base before the implementer runs again. A fail
// or a cannot_meet ends the try and hands the task to the planner (ActFail with a Park): the decision is recorded, the
// build holds parked, and the epic parks. An ask holds the build until the owner answers its question, with the
// decisions carried out cleared, since the answer is a change. A rerun by the implementer that changes nothing and
// waits on no task, on a request its escalation holds, is a resume (resumes): the step is sent the ruling as its nudge,
// and the build returns to implement on that same step, with no new step started (ActResumeHeld).
func carry(view View, ret orchestratorReturn, fallback Action) Action {
	if refusals := stateRefusals(ret, view.Task, view.Peers); len(refusals) > 0 {
		return orchestratorRerun(view, view.Step.End, refusals, refusals)
	}
	var key string
	if slices.Contains([]string{decisionRerun, decisionGrant, decisionReBrief}, ret.Decision) {
		key = decisionKey(view, ret)
		if earlier, repeated := repeatOf(view.Task.Build.Decided, key); repeated {
			return repeatPark(view, ret, earlier)
		}
	}
	seq := view.Task.Seq
	next := view.Task.Build
	next.Decisions++
	decision := &store.TaskDecision{
		ID: fmt.Sprintf("%s-request-%d", taskLabel(seq), next.Decisions), Text: recordedText(view, ret),
	}
	newTry := endedTry(view.Task) || ret.handoff(view.Task)
	carried := ret.record(decision.ID, key, next.Decided, newTry)
	if resumes(view, ret) {
		next.Stage = StageImplement
		next.NoVerdicts = ""
		next.Decided = remember(next.Decided, carried)
		return Action{
			Kind: ActResumeHeld, Next: next, Decision: decision, ID: view.Task.Build.Step,
			Reason: "The orchestrator ruled: " + ret.Reason, StepHeld: escalationHeld(view.Returned),
		}
	}
	switch ret.Decision {
	case decisionFail:
		decision.Refused = requestRefusals(view, nil)
		return Action{
			Kind: ActFail, Reason: ret.Failure, NeedsFiles: ret.NeedsFiles, Decision: decision,
			Move: store.RungMove{MovedBy: store.MovedByFailDecision}, Park: handOffText(view, ret),
		}
	case decisionCannotMeet:
		return Action{
			Kind: ActFail, Reason: ret.Failure, NeedsFiles: ret.NeedsFiles, Decision: decision,
			Move: store.RungMove{MovedBy: store.MovedByCannotMeet}, Park: handOffText(view, ret),
		}
	case decisionAsk:
		return carryQuestion(view, ret, next, decision)
	}
	next.Stage = StageImplement
	if slices.Contains(ret.Version.Changed, "evidence") {
		next.Stage = StageRed
		next.ProofPos = 0
	}
	next.Rerun++
	next.NoVerdicts = ""
	next.Step = ""
	next.Failure = fallbackText(fallback)
	next.Decided = remember(next.Decided, carried)
	if requestsContext(view) {
		next.Failure += "; " + grantedText(ret.Version.Files)
	}
	decision.Refused = requestRefusals(view, ret.Version.Files)
	if len(ret.AfterTasks) > 0 {
		next.Held = HeldWaiting
		next.After = afterText(ret.AfterTasks)
	}
	if newTry {
		tried := store.ClimbedBuild(view.Task.Build, store.RungOf(view.Task.Build)+1, next.Failure)
		tried.Stage, tried.Held, tried.After = next.Stage, next.Held, next.After
		tried.Decisions, tried.Decided = next.Decisions, next.Decided
		return Action{
			Kind: ActTry, Next: tried, Decision: decision, Version: versionInput(view, ret),
			Reason: fallbackText(fallback),
		}
	}
	return Action{Kind: ActDecide, Next: next, Decision: decision, Version: versionInput(view, ret)}
}

func carryQuestion(view View, ret orchestratorReturn, next store.TaskBuild, decision *store.TaskDecision) Action {
	next.Held = HeldAsked
	next.Decided = ""
	question := ret.Question
	text := fmt.Sprintf("%s (%s): %s", taskLabel(view.Task.Seq), question.Catastrophe, question.Text)
	return Action{
		Kind: ActAsk, Next: next, Reason: text, Decision: decision,
		Question: &store.EpicQuestionInput{
			Label: question.Label, Text: text, Choices: question.Choices, Recommended: question.Recommended,
			Why: question.Why, Confidence: question.Confidence,
		},
	}
}

// A grant or resume within the same try preserves its pending request for a fresh measurement.
func (ret orchestratorReturn) record(id, key, history string, newTry bool) seen {
	return seen{Name: id, Key: key, Remeasure: ret.Remeasure || !newTry && remeasures(history)}
}

// fallbackText returns the failure orreryd gives the implementer's step a decision answers: the failure fallback moves
// the build to when it moves it, and the reason it ends the try with otherwise.
func fallbackText(fallback Action) string {
	if fallback.Kind == ActMove {
		return fallback.Next.Failure
	}
	return fallback.Reason
}

// resumes reports whether ret, an orchestrator's done return on the request of view, resumes the implementer step the
// request holds: a rerun by the implementer that changes no part of the spec and waits on no task, on a request whose
// try is open. The step has no end while its escalation holds it, or after an earlier pass resumed it (escalationHeld),
// so the request's step must be unended for this to apply. A failed try is not a request, and its next try is started,
// never resumed.
func resumes(view View, ret orchestratorReturn) bool {
	return ret.Decision == decisionRerun && !ret.handoff(view.Task) && len(ret.Version.Changed) == 0 &&
		len(ret.AfterTasks) == 0 && !endedTry(view.Task) && view.Returned != nil && view.Returned.End == ""
}

// requestsContext reports whether the implementer step an orchestrate unit decides ended returned with needs_context,
// so the files it names are the files its request asked for.
func requestsContext(view View) bool {
	return view.Returned != nil && view.Returned.End == endReturned && view.Returned.Status == statusNeedsContext
}

// grantedText returns what the implementer of a needs_context request is told of an orchestrator's rerun or grant: the
// files its version granted, or that none were. It names no other file.
func grantedText(granted []string) string {
	if len(granted) == 0 {
		return "the orchestrator granted none"
	}
	return "the orchestrator granted " + strings.Join(granted, ", ")
}

// requestRefusals returns the files a rerun, grant or fail of a needs_context request refuses: the files its return
// declares that the task of view does not own and the decision's version, added, does not add. A request that is not
// needs_context refuses none.
func requestRefusals(view View, added []string) []string {
	if !requestsContext(view) {
		return nil
	}
	ret, _ := parseImplementerReturn(view.Returned.Result)
	var refused []string
	for _, file := range declaredPaths(ret.DeclaredFiles) {
		if slices.Contains(view.Task.Files, file) || slices.Contains(added, file) || slices.Contains(refused, file) {
			continue
		}
		refused = append(refused, file)
	}
	return refused
}

// versionInput returns the version ret stores on the task of view: the step the orchestrator ran, ret's reason and
// files, and each replacement explicitly present in the version.
func versionInput(view View, ret orchestratorReturn) store.TaskVersionInput {
	version := ret.Version
	in := store.TaskVersionInput{
		Source: store.SourceOrchestrator, Step: view.Step.ID, Reason: ret.Reason, Files: version.Files,
		Remove: version.Remove,
	}
	if ret.handoff(view.Task) {
		in.Writer, in.WriterReason = ret.Writer, ret.Reason
	}
	if slices.Contains(version.Changed, "deliverable") {
		in.Deliverable = &version.Deliverable
	}
	if slices.Contains(version.Changed, "test_changes") {
		in.TestChanges = &version.TestChanges
	}
	if slices.Contains(version.Changed, "gate") {
		in.Gate = &version.Gate
	}
	if slices.Contains(version.Changed, "evidence") {
		in.Evidence = &version.Evidence
	}
	return in
}

// escalatedMark is what the head of an epic decision carries when the request it decided was an implementer's
// escalation (recordedText). The decision record keeps no other trace of the request, so WatchEscalation finds the
// rulings on escalations by it (escalatedDecision).
const escalatedMark = " (escalated)"

// recordedText returns the text of the epic decision that records ret, carried out on the request or failed try of
// view: decisionText, with escalatedMark in its head when the request was an implementer's escalation
// (escalatedRequest).
func recordedText(view View, ret orchestratorReturn) string {
	head := decisionHead(view.Task.Seq, ret)
	if escalatedRequest(view) {
		head += escalatedMark
	}
	return head + ": " + ret.Reason
}

// escalatedRequest reports whether view's orchestrate unit decides a request its implementer's escalation made: the
// implementer step it reads is held by its escalation or ended escalated, and its try is open, since a failed try's
// decision answers the try and not the escalation that failed it.
func escalatedRequest(view View) bool {
	return !endedTry(view.Task) && view.Returned != nil && escalated(view.Returned)
}

// escalatedDecision reports whether the epic decision text is a decision on an escalated request (recordedText): its
// head, the text before the first `: `, ends in escalatedMark.
func escalatedDecision(text string) bool {
	head, _, _ := strings.Cut(text, ": ")
	return strings.HasSuffix(head, escalatedMark)
}

// decisionText returns the text of the decision that records ret on task seq, which the orchestrator's prompt names in
// its history: decisionHead, then `: ` and the reason.
func decisionText(seq int64, ret orchestratorReturn) string {
	return decisionHead(seq, ret) + ": " + ret.Reason
}

// decisionHead returns the head of the epic decision that records ret on task seq: `T<seq> <decision>`, with the files
// a grant's version adds, the catastrophe of an ask and the tasks a rerun or grant waits for.
func decisionHead(seq int64, ret orchestratorReturn) string {
	head := taskLabel(seq) + " " + ret.Decision
	if ret.Remeasure {
		head += " with another sample"
	}
	switch ret.Decision {
	case decisionGrant:
		head += " " + strings.Join(ret.Version.Files, ", ")
	case decisionAsk:
		head += " (" + ret.Question.Catastrophe + ")"
	}
	if len(ret.AfterTasks) > 0 {
		labels := make([]string, 0, len(ret.AfterTasks))
		for _, after := range ret.AfterTasks {
			labels = append(labels, taskLabel(after))
		}
		head += " after " + strings.Join(labels, ", ")
	}
	return head
}

// decideWait returns the action for a build held waiting. It waits while the epic is paused or parked. A task it waits
// for, as its orchestrator's after_tasks named, that is lost, or is not a task of the epic, will never be integrated
// as it stands. The build keeps waiting, and the planner, whose judgement it is, is woken with the loss once: it can
// reopen or retry that task, after which the build waits on it again, or fail the waiting task. In one move the
// build's failure gains the loss, `T<seq> waits after T<n> (after_tasks), which <why>`, so its next implementer and any
// orchestrator it asks read it, and a trigger with that cause wakes the planner (afterLost). A loss whose trigger id the
// epic already holds (View.Woken), in any state, has woken the planner, so it moves nothing; a loss after either task
// was reopened has a trigger id of its own, so it wakes the planner again. The build waits while a task it waits for
// is pending or lost. Once every one is integrated, the build resumes on NewBase: its worktree moves there, and the build is stored
// with that base and no hold. Its After stays, the record of the tasks it waited for.
// A wait recorded before a split may still name the retired parent. Persist its current
// replacements on the same move as any loss or resume, or alone while still waiting.
func decideWait(view View) Action {
	if unitStopped(view) {
		return Action{Kind: ActNone}
	}
	build := view.Task.Build
	var woken []store.NodeTrigger
	waiting := false
	after := peerSplits(view.Peers).Resolve(AfterSeqs(build.After))
	for _, seq := range after {
		peer, ok := peerOf(view.Peers, seq)
		switch {
		case !ok:
			woken = append(woken, afterLost(view, store.ChangeTask{Seq: seq}, "is not a task of the epic"))
			waiting = true
		case peer.Task.Status == store.TaskSplit:
			woken = append(woken, afterLost(view, peer.Task, "has an incomplete split"))
			waiting = true
		case peer.State == Lost:
			woken = append(woken, afterLost(view, peer.Task, peer.Why))
			waiting = true
		default:
			waiting = waiting || peer.State != Integrated
		}
	}
	next := build
	next.After = afterText(after)
	var triggers []store.NodeTrigger
	for _, loss := range woken {
		if slices.Contains(view.Woken, loss.ID) {
			continue
		}
		triggers = append(triggers, loss)
		if !strings.Contains(next.Failure, loss.Cause) {
			next.Failure = joinFailure(next.Failure, loss.Cause)
		}
	}
	if len(triggers) > 0 || (waiting && next.After != build.After) {
		return Action{Kind: ActMove, Next: next, Triggers: triggers}
	}
	if waiting {
		return Action{Kind: ActNone}
	}
	return resumeWait(view, next)
}

// resumeWait preserves the writer's rerun and refs guard on the new base.
func resumeWait(view View, next store.TaskBuild) Action {
	next = onBase(view.Task, next, view.NewBase)
	next.Held = ""
	return Action{Kind: ActResume, Next: next, Revision: view.NewBase}
}

// A commission can come back either directly from acceptance or through
// send_back. In both cases the checkout and the comparison have distinct bases.
func correctingAssignment(task store.ChangeTask) bool {
	// after_tasks requests a real move onto a dependency. Measure
	// that new checkout as for other independently planned work.
	return task.DirectAssignment() && task.Build.After == "" &&
		(task.Generation > 0 || task.SubmissionFinding() != "")
}

// onBase returns next, a build of task, moved onto base. Ordinary captures are
// looked up at the new revision by checkingDue unless a refs snapshot is already
// held. Collected proofs are linked directly on the build. Detach those links
// on a base change, keeping the original runs in the evidence store.
func onBase(task store.ChangeTask, next store.TaskBuild, base string) store.TaskBuild {
	// The checkout can advance during a release correction. Its Git base
	// is the refused submission. The evidence still spans the whole Change.
	if correctingAssignment(task) {
		return next
	}
	collected := next.RedRun != "" || next.ProofRuns != ""
	snapshot := next.Refs != "" && task.OrdinaryCaptures()
	if next.Base != base && (collected || snapshot) {
		next.Stage = StageRed
		next.ProofPos = 0
		next.RedRun, next.GreenRun, next.ProofRuns = "", "", ""
	}
	next.Base = base
	return next
}

// afterLost returns the trigger that tells the planner the task of view waits, after its orchestrator's after_tasks,
// on dep, which will not be integrated as it stands, for why. Its cause is `T<seq> waits after T<n> (after_tasks),
// which <why>`, worded apart from a depends_on loss's `T<seq> lost dependency T<n>: <why>`, since the two are different
// waits. Its id is the planner's lost-dependency trigger scheme: the prefix `lost:` and a hash of the epic, the task and
// its generation, and dep's generation with the cause, so the same loss wakes the planner once, and a loss after either
// task was reopened, or for another reason, wakes it again.
func afterLost(view View, dep store.ChangeTask, why string) store.NodeTrigger {
	cause := fmt.Sprintf("%s waits after %s (after_tasks), which %s", taskLabel(view.Task.Seq), taskLabel(dep.Seq), why)
	return store.NodeTrigger{
		ID: lostTriggerPrefix + store.NodeRunID(
			view.Epic, taskLabel(view.Task.Seq), view.Task.Generation, fmt.Sprintf("%d %s", dep.Generation, cause),
		),
		Cause: cause,
	}
}

// lostTriggerPrefix is the prefix of the id of a trigger that wakes the planner for a task that waits on a task that
// will not be integrated, the one the depends_on waits of the epic's flow use too.
const lostTriggerPrefix = "lost:"

// joinFailure returns failure with text added after it, joined with `; `, or text alone when failure is empty.
func joinFailure(failure, text string) string {
	if failure == "" {
		return text
	}
	return failure + "; " + text
}

// decideAsked returns the action for a build held on its question to the owner: once the question is no longer open,
// the hold ends and the orchestrate unit runs again under its next decision count.
func decideAsked(view View) Action {
	if !view.Answered {
		return Action{Kind: ActNone}
	}
	next := view.Task.Build
	next.Held = ""
	next.Question = 0
	return Action{Kind: ActMove, Next: next}
}
