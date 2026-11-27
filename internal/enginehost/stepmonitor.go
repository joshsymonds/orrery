package enginehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/haikuprompt"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepMonitorSchema is the JSON schema the monitor's reply must match: one of the watch's four verdicts and a one-line
// account of what the step is doing now.
const stepMonitorSchema = `{
	"type": "object",
	"properties": {
		"verdict": {"type": "string", "enum": ["progressing", "long_command", "looping", "wedged"]},
		"doing": {"type": "string"}
	},
	"required": ["verdict", "doing"],
	"additionalProperties": false
}`

// stepMonitorDoingBytes is the longest doing line kept.
const stepMonitorDoingBytes = 200

// stepMonitorInstruction closes the monitor's input, after its tagged parts. It defines each verdict, says what each one
// makes the watch do, and asks for the doing line.
const stepMonitorInstruction = "A coding step has tripped a watch. Judge what it is doing from the recent events, " +
	"its earlier nudges, your earlier verdicts on it and the rounds it was sent back for failing its checks since it " +
	"last passed them: rounds that fail alike, however many commits they made, are no progress.\n" +
	"Verdicts, and what each makes the watch do:\n" +
	"- " + watchVerdictProgressing + ": real progress since the last check. The step carries on.\n" +
	"- " + watchVerdictLongCommand + ": waiting on one long command still plausibly working, such as tests or a build. " +
	"The step carries on, and a tool call that tripped the watch is asked about again after 30 more minutes.\n" +
	"- " + watchVerdictLooping + ": repeating actions without progress.\n" +
	"- " + watchVerdictWedged + ": stuck, no sign of recovery.\n" +
	"A looping or wedged verdict nudges the step: its turn is interrupted, and it is told your doing line and to " +
	"continue or return. When a nudge has landed and no verdict since has said the step carries on, as earlier_nudges " +
	"says, a looping or wedged verdict ends the step instead.\n" +
	"Also give doing: one line under 100 characters saying what the step is doing now."

// errStepMonitorVerdict reports a monitor reply whose verdict is not one of the four.
var errStepMonitorVerdict = errors.New("enginehost: monitor verdict is not one of the four")

// errStepMonitorDoing reports a monitor reply with no doing line after trimming.
var errStepMonitorDoing = errors.New("enginehost: monitor doing line is empty")

// stepMonitorInput builds the monitor's stdin from the trip's why sentence, the step's earlier nudges with what a looping
// or wedged verdict does now, the monitor's earlier verdicts on the step, the rounds sent back since the step last
// passed its checks, and the recent events.
func stepMonitorInput(why, nudges, verdicts, rounds, recent string) string {
	return haikuprompt.Input(stepMonitorInstruction,
		haikuprompt.Part{Tag: "why", Text: why},
		haikuprompt.Part{Tag: "earlier_nudges", Text: nudges},
		haikuprompt.Part{Tag: "earlier_verdicts", Text: verdicts},
		haikuprompt.Part{Tag: "rounds", Text: rounds},
		haikuprompt.Part{Tag: "recent_events", Text: recent},
	)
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

// parseStepMonitor reads the monitor's reply. It returns the verdict and the doing line, trimmed, reduced to its first
// line, and cut to stepMonitorDoingBytes at a rune boundary. It fails when the reply is not JSON, its verdict is not
// one of the four, or its doing line is blank.
func parseStepMonitor(raw json.RawMessage) (verdict, doing string, err error) {
	var reply struct {
		Verdict string `json:"verdict"`
		Doing   string `json:"doing"`
	}
	err = json.Unmarshal(raw, &reply)
	if err != nil {
		return "", "", fmt.Errorf("enginehost: monitor reply is not JSON: %w", err)
	}
	verdicts := []string{watchVerdictProgressing, watchVerdictLongCommand, watchVerdictLooping, watchVerdictWedged}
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
