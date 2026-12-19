// Command journey-eval reports observed work in sanitized offline Journey reports.
// Supply the expected full revision and one or more scenario.json paths.
// The verdict is the Journey's, including for successful negative controls.
package main

import (
	"encoding/json"
	jsonwire "encoding/json/v2"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
	"github.com/joshsymonds/orrery/internal/journeys/timeline"
)

const (
	phaseStart    = "start"
	phaseEnd      = "end"
	outcomeFailed = "failed"
)

type work struct {
	Starts         int `json:"starts"`
	Prompts        int `json:"prompts"`
	PromptBytes    int `json:"promptBytes"`
	FailedPrompts  int `json:"failedPrompts"`
	Commands       int `json:"commands"`
	CommandReplies int `json:"commandReplies"`
	CommandBytes   int `json:"commandBytes"`
	FailedCommands int `json:"failedCommands"`
}

type summary struct {
	Scenario         string              `json:"scenario"`
	Revision         string              `json:"revision"`
	Verdict          string              `json:"verdict"`
	Failure          string              `json:"failure"`
	Checks           map[string]bool     `json:"checks"`
	Ambiguity        []string            `json:"ambiguity"`
	ElapsedNs        int64               `json:"elapsedNs"`
	Roles            map[string]work     `json:"roles"`
	Attempts         map[string]*attempt `json:"attempts"`
	Total            work                `json:"total"`
	GoTests          map[string]int      `json:"goTests"`
	Proof            map[string]int      `json:"proof"`
	AssessmentPages  int                 `json:"assessmentPages"`
	AssessmentBytes  int                 `json:"assessmentBytes"`
	OwnerAcceptances int                 `json:"ownerAcceptances"`
	Interventions    int                 `json:"interventions"`
	RecoveryEvents   int                 `json:"recoveryEvents"`
	Provider         map[string]any      `json:"provider"`
}

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: journey-eval REVISION SCENARIO.json [SCENARIO.json ...]")
		os.Exit(2)
	}
	if !run(os.Args[1:], os.Stdout) {
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) bool {
	ok := true
	enc := json.NewEncoder(out)
	for _, path := range args[1:] {
		data, err := os.ReadFile(path)
		var report timeline.Evidence
		if err != nil || jsonwire.Unmarshal(data, &report, json.FormatDurationAsNano(true),
			jsonwire.RejectUnknownMembers(true)) != nil {
			ok = false
			if err := enc.Encode(map[string]any{"verdict": "unknown",
				"ambiguity": []string{"unreadable or malformed Journey report"}}); err != nil {
				return false
			}
			continue
		}
		s := measure(report)
		s.validate(report, args[0], filepath.Base(path))
		if err := enc.Encode(s); err != nil {
			return false
		}
		if s.Verdict != "pass" || len(s.Ambiguity) != 0 {
			ok = false
		}
	}
	return ok
}

func measure(r timeline.Evidence) summary {
	s := summary{
		Scenario: r.Name, Revision: r.Revision, ElapsedNs: r.Elapsed.Nanoseconds(),
		Verdict: "fail", Failure: r.Failure, Ambiguity: []string{},
		Checks: map[string]bool{}, Roles: map[string]work{}, Attempts: map[string]*attempt{},
		Proof: map[string]int{}, GoTests: map[string]int{},
		// Journey peers are scripted. Neither a process nor a turn is a billing record.
		Provider: map[string]any{"source": "offline", "billedTokens": nil,
			"cacheReadTokens": nil, "cacheWriteTokens": nil, "spend": nil},
	}
	if r.Passed {
		s.Verdict = "pass"
	}
	seq := map[string]uint64{}
	for i, e := range r.Events {
		seq[e.Source]++
		if e.ID == "" || e.Source == "" || e.Name == "" || seq[e.Source] != e.Seq || e.Bytes < 0 ||
			e.Elapsed < 0 || (i > 0 && r.Events[i-1].Elapsed > e.Elapsed) {
			s.Ambiguity = append(s.Ambiguity, fmt.Sprintf("invalid event %d", i+1))
			continue
		}
		s.observe(e)
	}
	for _, a := range s.Attempts {
		if a.prompt.ID != "" || a.command.ID != "" {
			s.Ambiguity = append(s.Ambiguity, "incomplete peer work on "+a.launch.Attempt)
		}
	}
	return s
}

func (s *summary) observe(e journeys.Event) {
	switch {
	case e.Kind == journeys.Protocol:
		s.protocol(e)
	case e.Kind == journeys.Proof:
		s.Proof[e.Name]++
	case e.Kind == journeys.Recovery:
		s.RecoveryEvents++
	case e.Kind == journeys.Intervention:
		s.Interventions++
	case e.Source == "go-tests" && e.Kind == journeys.Command:
		s.GoTests[e.Name]++
	case e.Source == "peer" && (e.Kind == journeys.Process || e.Kind == journeys.Prompt || e.Kind == journeys.Command):
		if !s.record(e) {
			s.Ambiguity = append(s.Ambiguity, "invalid peer work at "+e.ID)
			return
		}
		w := s.Roles[e.Role]
		w.count(e)
		s.Roles[e.Role] = w
		s.Total.count(e)
		s.Attempts[e.Attempt].count(e)
	}
}

func (s *summary) protocol(e journeys.Event) {
	switch {
	case e.Source == "owner" && e.Name == "begin" && e.Outcome == "accepted":
		s.OwnerAcceptances++
	case e.Source == "observer" && e.Name == "assessment-page":
		a := s.Attempts[e.Attempt]
		if a == nil || e.Role != "director" || a.Role != e.Role || e.Bytes <= 0 ||
			e.Bytes > a.CommandBytes-a.pageBytes {
			s.Ambiguity = append(s.Ambiguity, "unattributed assessment page at "+e.ID)
			return
		}
		a.pageBytes += e.Bytes
		s.AssessmentPages++
		s.AssessmentBytes += e.Bytes
	}
}

type attempt struct {
	work
	Role                    string `json:"role"`
	launch, prompt, command journeys.Event
	pageBytes               int
}

// A peer registers once before its turns. The fixture emits no process end.
// Each command runs within a turn and its reply names the originating edge.
func (s *summary) record(e journeys.Event) bool {
	if e.Attempt == "" || !validRole.MatchString(e.Role) {
		return false
	}
	a := s.Attempts[e.Attempt]
	if e.Kind == journeys.Process {
		if a != nil || e.Name != "model" || !isStart(e) || e.Bytes != 0 {
			return false
		}
		s.Attempts[e.Attempt] = &attempt{Role: e.Role, launch: e}
		return true
	}
	if a == nil || a.Role != e.Role || a.launch.Host != e.Host {
		return false
	}
	return a.accept(e, s.Total)
}

func (a *attempt) accept(e journeys.Event, total work) bool {
	if e.Kind == journeys.Prompt {
		return a.command.ID == "" && e.Harness == a.launch.Harness &&
			e.Bytes <= math.MaxInt-total.PromptBytes && pair(&a.prompt, e)
	}
	return a.prompt.ID != "" && e.Bytes <= math.MaxInt-total.CommandBytes && pair(&a.command, e)
}

func isStart(e journeys.Event) bool {
	return e.Phase == phaseStart && e.Cause == "" && e.Outcome == ""
}

func pair(open *journeys.Event, e journeys.Event) bool {
	if isStart(e) {
		if open.ID != "" || (e.Kind == journeys.Command && e.Bytes != 0) {
			return false
		}
		*open = e
		return true
	}
	if e.Phase != phaseEnd || open.ID == "" || e.Cause != open.ID || e.Name != open.Name || open.Model != e.Model ||
		(e.Outcome != "ok" && e.Outcome != outcomeFailed) || (e.Kind == journeys.Prompt && e.Bytes != 0) {
		return false
	}
	*open = journeys.Event{}
	return true
}

// Preserve the parent's verdict separately from contradictions in its report.
// The required assertion list belongs to the suite, outside the sanitized data.
func (s *summary) validate(r timeline.Evidence, expected, filename string) {
	if r.Version != registry.Version || r.Name+".json" != filename || !validLabel.MatchString(r.Name) {
		s.Ambiguity = append(s.Ambiguity, "unexpected schema or scenario")
	}
	if r.Revision != expected || !fullRevision.MatchString(expected) {
		s.Ambiguity = append(s.Ambiguity, "unexpected or invalid revision")
	}
	s.checkVerdict(r)
	timing, err := timeline.Summarize(r.Events)
	if len(r.Events) == 0 || err != nil || !reflect.DeepEqual(timing, r.Time) {
		s.Ambiguity = append(s.Ambiguity, "missing or inconsistent timeline")
	}
	if r.Elapsed <= 0 || r.Elapsed < timing.Wall {
		s.Ambiguity = append(s.Ambiguity, "invalid elapsed time")
	}
}

func (s *summary) checkVerdict(r timeline.Evidence) {
	if r.Passed != (strings.TrimSpace(r.Failure) == "") || (r.Passed && len(r.Checks) == 0) {
		s.Ambiguity = append(s.Ambiguity, "inconsistent verdict")
	}
	for _, c := range r.Checks {
		if _, seen := s.Checks[c.Name]; seen || !validLabel.MatchString(c.Name) || (r.Passed && !c.Pass) {
			s.Ambiguity = append(s.Ambiguity, "invalid or contradictory check")
		}
		s.Checks[c.Name] = c.Pass
	}
}

var (
	fullRevision = regexp.MustCompile(`^[0-9a-f]{40}(-dirty)?$`)
	validLabel   = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	validRole    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
)

// Count launches and input at start, even if the process never returned.
// Command replies include failed output. Assessment pages already occur within it.
func (w *work) count(e journeys.Event) {
	switch {
	case e.Kind == journeys.Process && e.Name == "model" && e.Phase == phaseStart:
		w.Starts++
	case e.Kind == journeys.Prompt && e.Phase == phaseStart:
		w.Prompts++
		w.PromptBytes += e.Bytes
	case e.Kind == journeys.Prompt && e.Phase == phaseEnd && e.Outcome == outcomeFailed:
		w.FailedPrompts++
	case e.Kind == journeys.Command && e.Phase == phaseStart:
		w.Commands++
	case e.Kind == journeys.Command && e.Phase == phaseEnd:
		w.CommandReplies++
		w.CommandBytes += e.Bytes
		if e.Outcome == outcomeFailed {
			w.FailedCommands++
		}
	}
}
