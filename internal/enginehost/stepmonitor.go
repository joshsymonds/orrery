package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/haikuprompt"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepMonitorSchema is the JSON schema the monitor's reply must match for a step not offered escalate: one of the
// watch's four verdicts and a one-line account of what the step is doing now. stepMonitorSchemaEscalate is the schema
// of a step offered escalate, and stepMonitorSchemaFor picks between them.
const stepMonitorSchema = `{
	"type": "object",
	"properties": {
		"verdict": {"type": "string", "enum": ["progressing", "long_command", "looping", "wedged"]},
		"doing": {"type": "string"}
	},
	"required": ["verdict", "doing"],
	"additionalProperties": false
}`

// stepMonitorSchemaEscalate is stepMonitorSchema for a step offered escalate: its verdict enum adds escalate.
const stepMonitorSchemaEscalate = `{
	"type": "object",
	"properties": {
		"verdict": {"type": "string", "enum": ["progressing", "long_command", "looping", "wedged", "escalate"]},
		"doing": {"type": "string"}
	},
	"required": ["verdict", "doing"],
	"additionalProperties": false
}`

// stepMonitorSchemaFor returns the schema the monitor's reply must match: stepMonitorSchemaEscalate for a step offered
// escalate, and stepMonitorSchema for any other.
func stepMonitorSchemaFor(offered bool) string {
	if offered {
		return stepMonitorSchemaEscalate
	}
	return stepMonitorSchema
}

// stepMonitorDoingBytes is the longest doing line kept.
const stepMonitorDoingBytes = 200

// stepMonitorOpen opens the monitor's instruction, which closes its input after its tagged parts. It says what the
// watch judges from, and defines each verdict a step not offered escalate can get and what each makes the watch do.
const stepMonitorOpen = "A coding step has tripped a watch. Judge what it is doing from the recent events, " +
	"its earlier nudges, your earlier verdicts on it and the rounds it was sent back for failing its checks since it " +
	"last passed them: rounds that fail alike, however many commits they made, are no progress.\n" +
	"Queue time is not execution time. A tool can be open while Warden considers a command. " +
	"The broker wakes the executor on grant or denial. Prefer long_command during a normal wait. " +
	"Look for independent evidence of a stall before interrupting.\n" +
	"Verdicts, and what each makes the watch do:\n" +
	"- " + watchVerdictProgressing + ": real progress since the last check. The step carries on.\n" +
	"- " + watchVerdictLongCommand + ": waiting on one long command still plausibly working, such as tests or a build. " +
	"The step carries on, and a tool call that tripped the watch is asked about again after 5 more minutes.\n" +
	"- " + watchVerdictLooping + ": repeating actions without progress.\n" +
	"- " + watchVerdictWedged + ": stuck, no sign of recovery.\n"

// stepMonitorNudgeText says what a looping or wedged verdict does, after the verdicts.
const stepMonitorNudgeText = "A looping or wedged verdict nudges the step: its turn is interrupted, and it is told " +
	"your doing line and to continue or return. When a nudge has landed and no verdict since has said the step carries " +
	"on, as earlier_nudges says, a looping or wedged verdict ends the step instead.\n"

// stepMonitorDoingAsk asks for the doing line, which closes the instruction.
const stepMonitorDoingAsk = "Also give doing: one line under 100 characters saying what the step is doing now."

// stepMonitorInstruction closes the input of a step not offered escalate.
const stepMonitorInstruction = stepMonitorOpen + stepMonitorNudgeText + stepMonitorDoingAsk

// stepMonitorEscalateBullet is the escalate verdict's line among the verdicts of a step offered it.
const stepMonitorEscalateBullet = "- " + watchVerdictEscalate + ": the step stops at once and is handed to its " +
	"orchestrator with this evidence. Give it only as the paragraph after the nudges says.\n"

// stepMonitorEscalatePolicy says when a step offered escalate is given it: a long-running command is compared with the
// measured command durations and the rulings, and with its earlier runs, and escalated only when it runs well past its
// measured duration or a ruling shows the orchestrator cut such a command before. Churn is defined by time with few or no
// commits and repeated commands or tests.
const stepMonitorEscalatePolicy = "For this implementer step, a long-running command is not churn for its length " +
	"alone. Compare it with what this repository measured for such a command, and with the rulings on the task, which " +
	"measured_durations and rulings give. Its earlier runs, which command_history gives, are compared with it too. " +
	"Give escalate for it only when it runs well past that measured duration, or when a ruling shows the orchestrator " +
	"cut such a command before. Churn is a long stretch of time with few or no commits, or repeated commands or tests: " +
	"rewriting or restating the same work, or rerunning the same failing or hanging tests. For churn, and for such a " +
	"command, give escalate with no nudge first: the orchestrator decides what the step does next.\n"

// stepMonitorInstructionEscalate closes the input of a step offered escalate: its verdicts name escalate, and it says
// when to give it.
const stepMonitorInstructionEscalate = stepMonitorOpen + stepMonitorEscalateBullet + stepMonitorNudgeText +
	stepMonitorEscalatePolicy + stepMonitorDoingAsk

// stepMonitorInstructionFor returns the instruction that closes the monitor's input for a step offered escalate or not.
func stepMonitorInstructionFor(offered bool) string {
	if offered {
		return stepMonitorInstructionEscalate
	}
	return stepMonitorInstruction
}

// errStepMonitorVerdict reports a monitor reply whose verdict is not one of the verdicts its step is offered.
var errStepMonitorVerdict = errors.New("enginehost: monitor verdict is not one of the verdicts the step is offered")

// errStepMonitorDoing reports a monitor reply with no doing line after trimming.
var errStepMonitorDoing = errors.New("enginehost: monitor doing line is empty")

// stepMonitorNoWorktree is the work part of a step with no worktree, which a read-only step has.
const stepMonitorNoWorktree = "The step has no worktree."

// stepMonitorNoRulings is the rulings part of a step whose escalation gives no rulings, or has no escalation.
const stepMonitorNoRulings = "No rulings have been given on this step's task."

// stepMonitorDurationsHead heads the measured durations part, which holds one line per measured command.
const stepMonitorDurationsHead = "This repository's measured command durations:"

// stepMonitorDurations renders the repository's measured command durations under stepMonitorDurationsHead, one line
// each, or None. when there are none.
func stepMonitorDurations(durations []string) string {
	if len(durations) == 0 {
		return stepMonitorDurationsHead + "\nNone."
	}
	return stepMonitorDurationsHead + "\n" + strings.Join(durations, "\n")
}

// stepMonitorParts is the material of one monitor call, a text per part: why is the trip's sentence, wall the step's
// wall time since it started, work its commits and diff stat since its start, nudges its earlier nudges with what a
// looping or wedged verdict does now, verdicts the monitor's earlier verdicts on it, tools its long main-conversation
// tool calls, history the earlier runs of the commands of its open long Bash calls, durations the repository's measured
// command durations, rulings the rulings on its task, rounds the rounds sent back since it last passed its checks, and
// recent its recent events.
type stepMonitorParts struct {
	why, wall, work, nudges, verdicts, tools, history, durations, rulings, rounds, recent string

	// offered is whether the step is offered escalate, which picks the instruction that closes the input.
	offered bool
}

// tagged returns the parts in the order stepMonitorParts lists them, each under its tag.
func (p stepMonitorParts) tagged() []haikuprompt.Part {
	return []haikuprompt.Part{
		{Tag: "why", Text: p.why},
		{Tag: "wall_time", Text: p.wall},
		{Tag: "work_since_start", Text: p.work},
		{Tag: "earlier_nudges", Text: p.nudges},
		{Tag: "earlier_verdicts", Text: p.verdicts},
		{Tag: "long_tool_calls", Text: p.tools},
		{Tag: "command_history", Text: p.history},
		{Tag: "measured_durations", Text: p.durations},
		{Tag: "rulings", Text: p.rulings},
		{Tag: "rounds", Text: p.rounds},
		{Tag: "recent_events", Text: p.recent},
	}
}

// stepMonitorInput builds the monitor's stdin from its parts, each under its tag in the order stepMonitorParts lists
// them, then the instruction for a step offered escalate or not.
func stepMonitorInput(parts stepMonitorParts) string {
	return haikuprompt.Input(stepMonitorInstructionFor(parts.offered), parts.tagged()...)
}

// stepMonitorEvidence returns the tagged parts of the monitor's input without its instruction, laid out as haikuprompt
// lays them out. It is the watch evidence an escalate ends its step with.
func stepMonitorEvidence(parts stepMonitorParts) string {
	var out strings.Builder
	for _, part := range parts.tagged() {
		fmt.Fprintf(&out, "<%s>\n%s\n</%s>\n\n", part.Tag, strings.TrimRight(part.Text, "\n"), part.Tag)
	}
	return strings.TrimRight(out.String(), "\n")
}

// stepMonitorWork renders the commits a step made since the commit it started at, oldest first, and the diff stat from
// that commit to its worktree, uncommitted changes included. Both are read with git in dir on host. A git error is
// the text of its line, and does not fail the call.
func stepMonitorWork(ctx context.Context, host hostexec.Host, dir, start string) string {
	commits, err := stepGit(
		ctx, host, dir, "--no-optional-locks", "log", "--reverse", "--oneline", "--no-decorate", start+"..HEAD",
	)
	if err != nil {
		return "The commits since the step started could not be read: " + err.Error()
	}
	stat, err := stepGit(ctx, host, dir, "--no-optional-locks", "diff", "--stat", start)
	if err != nil {
		return "The diff stat since the step started could not be read: " + err.Error()
	}
	var out strings.Builder
	if commits == "" {
		out.WriteString("No commits since the step started.")
	} else {
		fmt.Fprintf(&out, "%d commits since the step started, oldest first:\n%s",
			strings.Count(commits, "\n")+1, commits)
	}
	out.WriteString("\n")
	if stat == "" {
		out.WriteString("No tracked changes since the step started.")
	} else {
		out.WriteString("Diff stat since the step started, uncommitted changes included:\n" + stat)
	}
	return out.String()
}

// stepMonitorEscalationOf asks escalation for the step's escalation. It returns whether the step is offered escalate,
// the rulings escalation gives for it, one per line, and the repository's measured command durations it gives, one per
// line. A nil escalation, and one that gives none, have the line that says so. A call that fails is offered nothing,
// and its text is the rulings and durations parts, and does not fail the monitor call.
func stepMonitorEscalationOf(
	ctx context.Context, escalation func(ctx context.Context) (StepEscalation, error),
) (offered bool, rulings, durations string) {
	if escalation == nil {
		return false, stepMonitorNoRulings, stepMonitorDurations(nil)
	}
	given, err := escalation(ctx)
	if err != nil {
		return false, "The rulings on this step's task could not be read: " + err.Error(),
			stepMonitorDurationsHead + "\nThe measured command durations could not be read: " + err.Error()
	}
	durations = stepMonitorDurations(given.Durations)
	if len(given.Rulings) == 0 {
		return given.Offered, stepMonitorNoRulings, durations
	}
	return given.Offered, strings.Join(given.Rulings, "\n"), durations
}

// stepMonitorRounds renders the rounds a step was sent back for since it last passed its checks, oldest first: each
// round's number and the lines its failed checks were compared by. A step with none has one line that says so.
func stepMonitorRounds(failures []store.StepLoopFailure) string {
	if len(failures) == 0 {
		return "No round has been sent back since the step last passed its checks."
	}
	var out strings.Builder
	for i, failure := range failures {
		if i > 0 {
			out.WriteByte('\n')
		}
		fmt.Fprintf(&out, "round %d failed: %s", failure.Round, strings.Join(failure.Lines, "; "))
	}
	return out.String()
}

// stepMonitorUnknown is what an exit or a killed flag a run does not record reads as.
const stepMonitorUnknown = "unknown"

// stepMonitorRunLine renders an earlier run of a command at a clock reading, as one line: its kind and how long ago it
// started, how long it ran, its exit, whether it was killed and its machine. An exit or a killed flag the run does not
// record reads as stepMonitorUnknown.
func stepMonitorRunLine(run store.ProcessRun, at time.Time) string {
	exit, killed := stepMonitorUnknown, stepMonitorUnknown
	if run.Exit != nil {
		exit = fmt.Sprint(*run.Exit)
	}
	if run.Killed != nil {
		killed = fmt.Sprint(*run.Killed)
	}
	ran := (time.Duration(run.RunUsec) * time.Microsecond).Round(time.Second)
	return fmt.Sprintf("%s ago, kind %s: ran %s, exit %s, killed %s, on machine %s.",
		max(at.Sub(run.Started), 0).Round(time.Second), run.Kind, ran, exit, killed, orNone(run.Machine))
}

// parseStepMonitor reads the monitor's reply. It returns the verdict and the doing line, trimmed, reduced to its first
// line, and cut to stepMonitorDoingBytes at a rune boundary. It fails when the reply is not JSON, its verdict is not
// one of the verdicts its step is offered (escalate only when offered), or its doing line is blank.
func parseStepMonitor(raw json.RawMessage, offered bool) (verdict, doing string, err error) {
	var reply struct {
		Verdict string `json:"verdict"`
		Doing   string `json:"doing"`
	}
	err = json.Unmarshal(raw, &reply)
	if err != nil {
		return "", "", fmt.Errorf("enginehost: monitor reply is not JSON: %w", err)
	}
	verdicts := []string{watchVerdictProgressing, watchVerdictLongCommand, watchVerdictLooping, watchVerdictWedged}
	if offered {
		verdicts = append(verdicts, watchVerdictEscalate)
	}
	if !slices.Contains(verdicts, reply.Verdict) {
		return "", "", fmt.Errorf("%w: %q", errStepMonitorVerdict, reply.Verdict)
	}
	doing = strings.TrimSpace(reply.Doing)
	if i := strings.IndexByte(doing, '\n'); i >= 0 {
		doing = strings.TrimSpace(doing[:i])
	}
	if doing == "" {
		return "", "", errStepMonitorDoing
	}
	if len(doing) > stepMonitorDoingBytes {
		n := stepMonitorDoingBytes
		for n > 0 && !utf8.RuneStart(doing[n]) {
			n--
		}
		doing = doing[:n]
	}
	return reply.Verdict, doing, nil
}
