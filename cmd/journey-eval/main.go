// Command journey-eval reports observed work in sanitized offline Journey reports.
// Supply the expected full revision and one or more scenario.json paths.
// The verdict is the Journey's, including for successful negative controls.
package main

import (
	"encoding/json"
	jsonwire "encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
	"github.com/joshsymonds/orrery/internal/journeys/timeline"
)

type work struct {
	Starts         int `json:"starts"`
	Prompts        int `json:"prompts"`
	PromptBytes    int `json:"promptBytes"`
	FailedPrompts  int `json:"failedPrompts"`
	Commands       int `json:"commands"`
	CommandBytes   int `json:"commandBytes"`
	FailedCommands int `json:"failedCommands"`
}

type summary struct {
	Scenario         string          `json:"scenario"`
	Revision         string          `json:"revision"`
	Verdict          string          `json:"verdict"`
	Failure          string          `json:"failure"`
	Checks           map[string]bool `json:"checks"`
	Ambiguity        []string        `json:"ambiguity"`
	ElapsedNs        int64           `json:"elapsedNs"`
	Roles            map[string]work `json:"roles"`
	Total            work            `json:"total"`
	GoTests          map[string]int  `json:"goTests"`
	Proof            map[string]int  `json:"proof"`
	OwnerAcceptances int             `json:"ownerAcceptances"`
	Interventions    int             `json:"interventions"`
	RecoveryEvents   int             `json:"recoveryEvents"`
	Provider         map[string]any  `json:"provider"`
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
		Checks: map[string]bool{}, Roles: map[string]work{},
		Proof: map[string]int{}, GoTests: map[string]int{},
		// Journey peers are scripted. Neither a process nor a turn is a billing record.
		Provider: map[string]any{"source": "offline", "billedTokens": nil,
			"cacheReadTokens": nil, "cacheWriteTokens": nil, "spend": nil},
	}
	if r.Passed {
		s.Verdict = "pass"
	}
	for _, e := range r.Events {
		switch {
		case e.Kind == journeys.Proof:
			s.Proof[e.Name]++
		case e.Kind == journeys.Recovery:
			s.RecoveryEvents++
		case e.Kind == journeys.Intervention:
			s.Interventions++
		case e.Source == "owner" && e.Kind == journeys.Protocol && e.Name == "begin" && e.Outcome == "accepted":
			s.OwnerAcceptances++
		case e.Source == "go-tests" && e.Kind == journeys.Command:
			s.GoTests[e.Name]++
		case e.Source == "peer":
			w := s.Roles[e.Role]
			w.count(e)
			s.Roles[e.Role] = w
			s.Total.count(e)
		}
	}
	return s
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
	if r.Passed != (strings.TrimSpace(r.Failure) == "") || (r.Passed && len(r.Checks) == 0) {
		s.Ambiguity = append(s.Ambiguity, "inconsistent verdict")
	}
	for _, c := range r.Checks {
		if _, seen := s.Checks[c.Name]; seen || !validLabel.MatchString(c.Name) || (r.Passed && !c.Pass) {
			s.Ambiguity = append(s.Ambiguity, "invalid or contradictory check")
		}
		s.Checks[c.Name] = c.Pass
	}
	timing, err := timeline.Summarize(r.Events)
	if len(r.Events) == 0 || err != nil || !reflect.DeepEqual(timing, r.Time) {
		s.Ambiguity = append(s.Ambiguity, "missing or inconsistent timeline")
	}
	if r.Elapsed <= 0 || r.Elapsed < timing.Wall {
		s.Ambiguity = append(s.Ambiguity, "invalid elapsed time")
	}
}

var (
	fullRevision = regexp.MustCompile(`^[0-9a-f]{40}(-dirty)?$`)
	validLabel   = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
)

// Count launches and input at start, even if the process never returned.
// Command replies include failed output. Assessment pages already occur within it.
func (w *work) count(e journeys.Event) {
	switch {
	case e.Kind == journeys.Process && e.Name == "model" && e.Phase == "start":
		w.Starts++
	case e.Kind == journeys.Prompt && e.Phase == "start":
		w.Prompts++
		w.PromptBytes += e.Bytes
	case e.Kind == journeys.Prompt && e.Phase == "end" && e.Outcome == "failed":
		w.FailedPrompts++
	case e.Kind == journeys.Command && e.Phase == "start":
		w.Commands++
	case e.Kind == journeys.Command && e.Phase == "end":
		w.CommandBytes += e.Bytes
		if e.Outcome == "failed" {
			w.FailedCommands++
		}
	}
}
