package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/store"
)

// The results of an agent gate's return that the verdict reads. A result that is neither holds nor fails is
// undetermined, so it never ends done.
const (
	verdictHolds        = "holds"
	verdictFails        = "fails"
	verdictUndetermined = "undetermined"
)

// verdictReturn is the part of an agent gate step's schema-valid return that the verdict reads.
type verdictReturn struct {
	Status   string           `json:"status"`
	Results  []verdictResult  `json:"results"`
	Findings []verdictFinding `json:"findings"`
}

// verdictResult is one entry of a return's results.
type verdictResult struct {
	Assertion string `json:"assertion"`
	Kind      string `json:"kind"`
	Result    string `json:"result"`
	Evidence  string `json:"evidence"`
}

// verdictFinding is one entry of a return's findings. Its claim and evidence are the reasoning a judge's verdict keeps,
// and its citation names the assertion it is about.
type verdictFinding struct {
	Citation string `json:"citation"`
	Claim    string `json:"claim"`
	Evidence string `json:"evidence"`
}

// assertionsCheck checks a schema-valid return of an agent gate step against the gate's assertions, by position: the
// results must be one per assertion, each with a result the verdict knows. A return that passes has the text and kind
// of each result filled in from the assertion at its position, whatever the agent wrote there. It returns the
// assertions check, the return it read, and value with the assertions filled in, which is the value the step keeps. A
// return that does not read, or does not pass, is returned as the agent gave it.
func (r *stepRun) assertionsCheck(
	round int, value json.RawMessage,
) (store.StepCheck, verdictReturn, json.RawMessage) {
	check := store.StepCheck{Round: round, Name: stepLoopAssertionsName, OK: true}
	var ret verdictReturn
	if err := json.Unmarshal(value, &ret); err != nil {
		check.OK = false
		check.Detail = fmt.Sprintf("read verdict: %v", err)
		return check, verdictReturn{}, value
	}
	if detail := assertionsMismatch(r.agentGate.Assertions, ret); detail != "" {
		check.OK = false
		check.Detail = detail
		return check, ret, value
	}
	filled, err := fillAssertions(value, r.agentGate.Assertions, ret)
	if err != nil {
		check.OK = false
		check.Detail = fmt.Sprintf("read verdict: %v", err)
		return check, ret, value
	}
	for i, assertion := range r.agentGate.Assertions {
		ret.Results[i].Assertion, ret.Results[i].Kind = assertion.Text, assertion.Kind
	}
	return check, ret, filled
}

// assertionsMismatch returns the first way ret's results differ from assertions, or "" when they agree. The results
// must be one per assertion, read by position, and each result must be holds, fails or undetermined. The text and kind
// a result carries are not required: the assertion at its position supplies them. A result whose text is that of the
// assertion at another position was moved, so the results are out of order and the return is sent back. A fails
// result needs a finding that cites it (citesResult), since a failure with nothing to show is no finding to act on.
func assertionsMismatch(assertions []gates.Assertion, ret verdictReturn) string {
	if len(ret.Results) != len(assertions) {
		return fmt.Sprintf("results has %d entries for %d assertions", len(ret.Results), len(assertions))
	}
	for i, res := range ret.Results {
		switch res.Result {
		case verdictHolds, verdictFails, verdictUndetermined:
		default:
			return fmt.Sprintf("result %d of assertion %q is %q, want holds, fails or undetermined",
				i+1, assertions[i].Text, res.Result)
		}
		if j := slices.IndexFunc(assertions, func(a gates.Assertion) bool { return a.Text == res.Assertion }); j >= 0 &&
			j != i {
			return fmt.Sprintf("result %d names assertion %d, %q: give the results in declaration order, one per "+
				"assertion", i+1, j+1, res.Assertion)
		}
		if res.Result == verdictFails && !citesResult(ret.Findings, i, assertions[i].Text, res.Assertion) {
			return fmt.Sprintf("result %d fails assertion %q and no finding cites it: add a finding whose citation "+
				"is the assertion's text or its number, %d", i+1, assertions[i].Text, i+1)
		}
	}
	return ""
}

// citesResult reports whether a finding among findings cites the result at index i, whose assertion's text is text and
// which the gate wrote as written: by the assertion's text, by the text the result itself carries, or by its number
// counted from 1, alone or as `assertion <n>`, `result <n>` or `#<n>`.
func citesResult(findings []verdictFinding, i int, text, written string) bool {
	n := strconv.Itoa(i + 1)
	return slices.ContainsFunc(findings, func(f verdictFinding) bool {
		citation := strings.TrimSpace(f.Citation)
		switch citation {
		case text, n, "#" + n, "assertion " + n, "result " + n:
			return true
		}
		return written != "" && citation == strings.TrimSpace(written)
	})
}

// fillAssertions returns value with the assertion and kind of each result set to those of the assertion at its
// position. A value whose results already carry them is returned unchanged, byte for byte. Any other value is encoded
// again with every other key it holds kept, so its object keys come out in sorted order.
func fillAssertions(value json.RawMessage, assertions []gates.Assertion, ret verdictReturn) (json.RawMessage, error) {
	if carriesAssertions(assertions, ret) {
		return value, nil
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(value, &root); err != nil {
		return nil, fmt.Errorf("decode return: %w", err)
	}
	var results []map[string]json.RawMessage
	if err := json.Unmarshal(root["results"], &results); err != nil {
		return nil, fmt.Errorf("decode results: %w", err)
	}
	for i, assertion := range assertions {
		text, err := json.Marshal(assertion.Text)
		if err != nil {
			return nil, fmt.Errorf("encode assertion %d: %w", i+1, err)
		}
		kind, err := json.Marshal(assertion.Kind)
		if err != nil {
			return nil, fmt.Errorf("encode kind of assertion %d: %w", i+1, err)
		}
		results[i]["assertion"], results[i]["kind"] = text, kind
	}
	encoded, err := json.Marshal(results)
	if err != nil {
		return nil, fmt.Errorf("encode results: %w", err)
	}
	root["results"] = encoded
	filled, err := json.Marshal(root)
	if err != nil {
		return nil, fmt.Errorf("encode return: %w", err)
	}
	return filled, nil
}

// carriesAssertions reports whether each of ret's results already carries the text and kind of the assertion at its
// position.
func carriesAssertions(assertions []gates.Assertion, ret verdictReturn) bool {
	for i, res := range ret.Results {
		if res.Assertion != assertions[i].Text || res.Kind != assertions[i].Kind {
			return false
		}
	}
	return true
}

// verdictReasons returns the reasons a return with status and ret does not end done, in order: each result that is
// not holds, and the status when it is not the step's done value. It is empty when the return ends done.
func (r *stepRun) verdictReasons(status string, ret verdictReturn) []string {
	var reasons []string
	for _, res := range ret.Results {
		switch res.Result {
		case verdictHolds:
			continue
		case verdictFails:
			reasons = append(reasons, "fails: "+res.Assertion)
		default:
			reasons = append(reasons, "undetermined: "+res.Assertion)
		}
	}
	if status != r.doneValue {
		reasons = append(reasons, "status "+status)
	}
	return reasons
}

// endVerdict ends an agent gate step whose return passed its checks. It ends done when no reason keeps the return from
// it, and gate_failed otherwise, with the reasons joined, then note when it is not empty, and the return kept. It makes
// no judge call either way.
func (r *stepRun) endVerdict(ctx context.Context, status string, ret verdictReturn, note string) {
	reasons := r.verdictReasons(status, ret)
	if len(reasons) == 0 {
		r.finish(ctx, stepLoopEndDone, status, "")
		return
	}
	if note != "" {
		reasons = append(reasons, note)
	}
	r.finish(ctx, stepLoopEndGateFailed, status, strings.Join(reasons, "; "))
}
