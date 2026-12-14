package enginehost

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
)

// fleetPromptBoard is an invented fleet read at 10:00 on 11 December 2026. Class gate has most 2, with gate-1 live and
// gate-2 launching, both instances of it. vermissian is a heard host no class launches. Two capture requests wait, and
// the first of them is r9, which waited 90 seconds.
func fleetPromptBoard() grants.FleetBoard {
	at := time.Date(2026, time.December, 11, 10, 0, 0, 0, time.UTC)
	return grants.FleetBoard{
		At: at,
		Machines: []grants.FleetBoardMachine{
			{
				Name: "gate-1", Class: "gate", CPUs: 64, BusyCPUs: 10, BusyRead: true, Cores: 6, MemBytes: 256 << 30,
				GPUs: 4, GPUBusy: 2, VRAMBytes: 96 << 30, VRAMUsed: 20 << 30, Runs: 1,
			},
			{Name: "gate-2", Class: "gate", CPUs: 64, MemBytes: 256 << 30, GPUs: 4, VRAMBytes: 96 << 30},
			{
				Name: "vermissian", CPUs: 16, BusyCPUs: 2, BusyRead: true, Cores: 1, MemBytes: 64 << 30, Runs: 1,
			},
		},
		Classes: []grants.FleetBoardClass{{Name: "gate", Live: 1, Launching: 1, Most: 2}},
		Waiting: waitingOf(grants.KindCapture, 2),
		First: []grants.BoardWait{
			{
				Request: "r9", Epic: "epic nine", Ref: "unit nine", Project: "orrery",
				Kind:    grants.KindCapture,
				Command: []string{"orrery", "capture", "nine"},
				Expected: grants.Expectation{
					Measured: true, PeakBytes: 8 << 30, CPUUsec: 6_000_000, WorkUsec: 1_000_000,
				},
				Since: at.Add(-90 * time.Second), Reason: grants.WaitCores,
			},
			{
				Request: "r10", Epic: "epic ten", Ref: "unit ten", Project: "orrery", Kind: grants.KindCapture,
				Command: []string{"orrery", "capture", "ten"},
				Expected: grants.Expectation{
					Measured: true, PeakBytes: 2 << 30, CPUUsec: 1_000_000, WorkUsec: 1_000_000,
				},
				Since: at.Add(-10 * time.Second), Reason: grants.WaitMemory,
			},
		},
	}
}

// waitingOf returns the waiting counts of a board that has n requests of kind waiting, as the board counts them.
func waitingOf(kind grants.Kind, n int) map[grants.Kind]int {
	counted := make(map[grants.Kind]int)
	counted[kind] = n
	return counted
}

// TestFleetWardenPromptRendersBoardWakeAndOutcome checks that the prompt of a step that has no earlier return holds the
// board's classes, machines and waiting requests, the reasons that woke the step with the lines of its launch's output,
// and the choices, and that it holds no outcome.
func TestFleetWardenPromptRendersBoardWakeAndOutcome(t *testing.T) {
	wake := grants.FleetWake{
		Reasons: []grants.FleetWakeReason{grants.FleetWakeNoRoom, grants.FleetWakeLaunchEnded},
		Why: "request r9 waits for cores no machine of gate has\nlast lines of the launch of gate:\n" +
			"  boot failed: no capacity",
		At: time.Date(2026, time.December, 11, 10, 5, 0, 0, time.UTC),
	}
	prompt := FleetWardenPrompt(FleetWardenPromptInput{Board: fleetPromptBoard(), Wake: wake})
	for _, want := range []string{
		"Fleet board, read at 2026-12-11T10:00:00Z.",
		"- class gate: live 1, launching 1, most 2.",
		"- gate-1, instance of class gate: 64 CPUs (10.0 busy), 6.0 cores granted, memory 256.0 GiB, " +
			"4 GPUs (2.0 busy), VRAM 96.0 GiB (20.0 GiB used), runs 1.",
		"- gate-2, instance of class gate: 64 CPUs (busy not read), 0.0 cores granted, memory 256.0 GiB, " +
			"4 GPUs (busy not read), VRAM 96.0 GiB (used not read), runs 0.",
		"- vermissian, heard host: 16 CPUs (2.0 busy), 1.0 cores granted, memory 64.0 GiB, 0 GPUs (0.0 busy), " +
			"VRAM 0 MiB (0 MiB used), runs 1.",
		"Waiting (2) by purpose: capture 2.",
		"- request r9, ref unit nine, epic epic nine, purpose capture, argv [\"orrery\",\"capture\",\"nine\"]. " +
			"Expected peak 8.0 GiB, 6.0 cores; waited 1m30s; reason cores.",
		"Woken at 2026-12-11T10:05:00Z by no room, launch ended.",
		"- request r9 waits for cores no machine of gate has",
		"    boot failed: no capacity",
		"Return one choice as JSON",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "Your last step decided") {
		t.Errorf("prompt of a step with no earlier return holds an outcome:\n%s", prompt)
	}
}

// TestFleetWardenPromptCountsWaitingBeyondTheFirstFive checks that a board with seven waiting requests lists the first
// five of them and says how many more wait.
func TestFleetWardenPromptCountsWaitingBeyondTheFirstFive(t *testing.T) {
	board := fleetPromptBoard()
	board.Waiting = waitingOf(grants.KindCapture, 7)
	first := board.First[0]
	board.First = nil
	for range 5 {
		board.First = append(board.First, first)
	}
	prompt := FleetWardenPrompt(FleetWardenPromptInput{Board: board})
	for _, want := range []string{"Waiting (7) by purpose: capture 7.", "- and 2 more waiting."} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
}

// TestFleetWardenPromptNamesWhatTheEngineRefusedOrCarriedOut checks the outcome of the last step. A refused launch names
// its class, the instances the board lists for it and its most, and a refused launch of a class the board does not list
// says that the class is not launched. A choice the engine carried out is said to be carried out.
func TestFleetWardenPromptNamesWhatTheEngineRefusedOrCarriedOut(t *testing.T) {
	launch := func(class string) FleetWardenReturn {
		return FleetWardenReturn{
			Choice: FleetLaunch, Class: class, Reason: "the queue needs a 6-core machine", NextLook: 300,
		}
	}
	for _, tc := range []struct {
		name string
		last FleetOutcome
		want []string
	}{
		{
			name: "a refused launch names the class, its instances and its most",
			last: FleetOutcome{Return: launch("gate"), Refused: "class gate is at its most"},
			want: []string{
				"Your last step decided launch of class gate (reason: the queue needs a 6-core machine).",
				"The engine refused it: class gate is at its most.",
				"Class gate has 2 instances (gate-1, gate-2): 1 live, 1 launching; its most is 2.",
			},
		},
		{
			name: "a refused launch of a class the board does not list says so",
			last: FleetOutcome{Return: launch("desk"), Refused: "no such class"},
			want: []string{"Class desk is not a launched class on this board."},
		},
		{
			name: "a choice the engine carried out is said to be carried out",
			last: FleetOutcome{Return: FleetWardenReturn{
				Choice: FleetWait, Reason: "gate-2 is still launching", NextLook: 60,
			}},
			want: []string{
				"Your last step decided wait (reason: gate-2 is still launching).",
				"The engine carried it out.",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompt := FleetWardenPrompt(FleetWardenPromptInput{
				Board: fleetPromptBoard(),
				Wake:  grants.FleetWake{Reasons: []grants.FleetWakeReason{grants.FleetWakeIdle}},
				Last:  tc.last,
			})
			for _, want := range tc.want {
				if !strings.Contains(prompt, want) {
					t.Errorf("prompt lacks %q:\n%s", want, prompt)
				}
			}
		})
	}
}

// TestFleetWardenPromptSchemaIsTheReturn checks the closed shape and the positive integer look across both checks.
func TestFleetWardenPromptSchemaIsTheReturn(t *testing.T) {
	if err := checkStepSchema(FleetWardenSchema()); err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Type                 string `json:"type"`
		AdditionalProperties *bool  `json:"additionalProperties"`
		Required             []string
		Properties           map[string]struct {
			Type string   `json:"type"`
			Enum []string `json:"enum"`
		}
	}
	if err := json.Unmarshal([]byte(FleetWardenSchema()), &schema); err != nil {
		t.Fatalf("schema is not JSON: %v", err)
	}
	if schema.Type != "object" || schema.AdditionalProperties == nil || *schema.AdditionalProperties {
		t.Fatal("want an object with additionalProperties false")
	}
	wantFields := map[string]string{
		"status": "string", "choice": "string", "class": "string", "instance": "string", "cause": "string",
		"tell": "string", "cleared": "boolean", "reason": "string", "nextLook": "integer",
	}
	gotFields := make(map[string]string)
	for name, field := range schema.Properties {
		gotFields[name] = field.Type
		if name != "status" && name != "choice" && len(field.Enum) != 0 {
			t.Errorf("unexpected enum for %s: %v", name, field.Enum)
		}
	}
	if !reflect.DeepEqual(gotFields, wantFields) {
		t.Fatalf("schema fields = %v, want %v", gotFields, wantFields)
	}
	slices.Sort(schema.Required)
	if want := []string{"choice", "nextLook", "reason", "status"}; !slices.Equal(schema.Required, want) {
		t.Fatalf("required = %v, want %v", schema.Required, want)
	}
	if got := schema.Properties["status"].Enum; !slices.Equal(got, []string{"done"}) {
		t.Fatalf("status enum = %v, want only done", got)
	}
	wantChoices := []string{"launch", "retire", "wait", "tell", "report"}
	if got := schema.Properties["choice"].Enum; !slices.Equal(got, wantChoices) {
		t.Fatalf("choice enum = %v, want %v", got, wantChoices)
	}
	for _, look := range []int{0, -1} {
		ret := FleetWardenReturn{Status: "done", Choice: FleetWait, Reason: "moving", NextLook: look}
		if err := CheckFleetWardenReturn(fleetPromptBoard(), ret); !errors.Is(err, ErrFleetNextLook) {
			t.Errorf("nextLook %d: got %v, want ErrFleetNextLook", look, err)
		}
	}
	check := fleetReturnCheck(grants.FleetBoard{})
	for _, look := range []string{"0", "-1", "1.5"} {
		value := json.RawMessage(`{"status":"done","choice":"wait","reason":"moving","nextLook":` + look + `}`)
		if err := validateReturn(FleetWardenSchema(), value); (err != nil) != (look == "1.5") {
			t.Fatalf("nextLook %s: schema must reject only the fraction, got %v", look, err)
		}
		if failures := check(t.Context(), value); len(failures) == 0 {
			t.Fatalf("return check accepted nextLook %s", look)
		}
	}
}

// TestFleetWardenPromptReturnCheckRefusals checks the return check against the invented fleet: a launch names a launched
// class, a retire names an instance of one, a tell and a report name a cause and have words, every choice needs a reason
// and a next look above zero, and a choice that is none of the five is refused. A heard host that no class launches is
// neither a class nor an instance.
func TestFleetWardenPromptReturnCheckRefusals(t *testing.T) {
	board := fleetPromptBoard()
	ok := FleetWardenReturn{Reason: "the queue waits for cores", NextLook: 300}
	with := func(r FleetWardenReturn, change func(*FleetWardenReturn)) FleetWardenReturn {
		change(&r)
		return r
	}
	for _, tc := range []struct {
		name string
		ret  FleetWardenReturn
		want error
	}{
		{"a launch of a launched class is carried out", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Class = FleetLaunch, "gate"
		}), nil},
		{"a launch of a class no class launches is refused", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Class = FleetLaunch, "desk"
		}), ErrFleetUnknownClass},
		{"a launch of a heard host is refused as a class", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Class = FleetLaunch, "vermissian"
		}), ErrFleetUnknownClass},
		{"a retire of an instance of a launched class is carried out", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Instance = FleetRetire, "gate-2"
		}), nil},
		{"a retire of a heard host no class launched is refused as an instance", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Instance = FleetRetire, "vermissian"
		}), ErrFleetUnknownInstance},
		{"a retire of a machine the board does not list is refused", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Instance = FleetRetire, "gate-9"
		}), ErrFleetUnknownInstance},
		{"a wait with a reason and a next look is carried out", with(ok, func(r *FleetWardenReturn) {
			r.Choice = FleetWait
		}), nil},
		{"a tell with a cause, words, a reason and a next look is carried out", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Cause, r.Tell = FleetTell, "gate at its most", "the gate class is at its most"
		}), nil},
		{"a tell that names no cause is refused", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Tell = FleetTell, "the gate class is at its most"
		}), ErrFleetEmptyCause},
		{"a tell with no words is refused", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Cause = FleetTell, "gate at its most"
		}), ErrFleetEmptyTell},
		{"a report with a cause and words is carried out", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Cause, r.Tell = FleetReport, "launch refused", "the launch of gate ends at once"
		}), nil},
		{"a report that names no cause is refused", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Tell = FleetReport, "the launch of gate ends at once"
		}), ErrFleetEmptyCause},
		{"a report with no words is refused", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Cause = FleetReport, "launch refused"
		}), ErrFleetEmptyTell},
		{"a wait that says the standing notice cleared is carried out", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Cleared = FleetWait, true
		}), nil},
		{"a wait with a blank reason is refused", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Reason = FleetWait, " \t "
		}), ErrFleetEmptyReason},
		{"a launch with no next look is refused", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Class, r.NextLook = FleetLaunch, "gate", 0
		}), ErrFleetNextLook},
		{"a tell with a negative next look is refused", with(ok, func(r *FleetWardenReturn) {
			r.Choice, r.Cause, r.Tell, r.NextLook = FleetTell, "gate at its most", "the gate class is at its most", -5
		}), ErrFleetNextLook},
		{"a choice that is none of the five is refused", with(ok, func(r *FleetWardenReturn) {
			r.Choice = "move"
		}), ErrFleetUnknownChoice},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckFleetWardenReturn(board, tc.ret)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("check refused %+v: %v", tc.ret, err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("check of %+v = %v, want %v", tc.ret, err, tc.want)
			}
		})
	}
}
