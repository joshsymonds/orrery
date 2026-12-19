// Command journey-eval reports observed work in sanitized offline Journey reports.
// Supply the expected full revision and one or more scenario.json paths.
// The verdict is the Journey's, including for successful negative controls.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/joshsymonds/orrery/internal/journeys"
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
		var s summary
		if err != nil || json.Unmarshal(data, &report) != nil {
			s = summary{Verdict: "unknown", Ambiguity: []string{"unreadable Journey report"}}
		} else {
			s = measure(report)
		}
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
	for _, c := range r.Checks {
		s.Checks[c.Name] = c.Pass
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
