package enginehost

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/node"
)

// wardenTestInput returns the input of a warden step on host box, read at a fixed time: one running capture, one
// waiting request, the host's sample and its load. The load is unread, and LoadErr says why, when loadErr is set.
func wardenTestInput(loadErr string) WardenPromptInput {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	return WardenPromptInput{
		Board: grants.Board{
			Host: "box",
			At:   at,
			Running: []grants.BoardRun{{
				Grant: "g1", Epic: "epic-a", Ref: "cap-1", Project: "/a", Kind: grants.KindCapture,
				Command: []string{"gradle", "test"},
				Expected: grants.Expectation{
					PeakBytes: 3 << 30, CPUUsec: 2500000, RunUsec: 60000000, Measured: true,
				},
				Current: 2 << 30, CurrentSeen: true, Since: at.Add(-150 * time.Second),
			}},
			Waiting: []grants.BoardWait{{
				Request: "req-2", Epic: "epic-b", Ref: "cap-2", Project: "/b", Kind: grants.KindCapture,
				Command: []string{"sleep", "9"}, Since: at.Add(-90 * time.Second), Reason: grants.WaitMemory,
			}},
			Sample: grants.HostSample{
				Host: "box", At: at, Read: true,
				State: grants.HostState{
					PressureSomeAvg10: 0.25, PressureRead: true, MemTotal: 8 << 30, MemAvailable: 4 << 30,
					CPUs: 4, BusyCPUs: 1.5, GateSliceMemory: 512 << 20,
				},
				GateSliceCPUPercent: 12.5,
			},
		},
		Load:    node.Load{LoadPercent: 150, MemoryPercent: 50},
		LoadErr: loadErr,
		Wake: grants.WardenWake{
			Host: "box", At: at,
			Reasons: []grants.WakeReason{grants.WakeBehindForecast, grants.WakeCheck},
			Why:     []string{"cap-1 of epic-a has run 2m30s, past its expected run of 1m0s"},
		},
		Last: "wait: kept the queue",
	}
}

// TestWardenBoard checks that the warden's prompt holds, in order, its role, who hears what, the host's board with each
// running and waiting request and the host's pressure, memory, gate slice and load, why the step woke, the last step's
// decision, what stands with the owner and in the failure ledger, and the choices, and that it holds no epic's history.
func TestWardenBoard(t *testing.T) {
	t.Parallel()
	prompt := WardenPrompt(wardenTestInput(""))
	parts := []string{
		"You are the warden of host box. Your job is to prevent congestion on this machine, and to rescue it",
		"Overpacking is the danger:",
		"Underpacking is yours to fix at this look:",
		"You are read-only: you change nothing except through the choice you return,",
		"Who hears what. The owner hears from you only what is the owner's call:",
		"A fault of the engine is not the owner's call:",
		"Board of host box, read at 2026-11-30T12:00:00Z.",
		"Running (1):",
		`- ref cap-1, grant g1, epic epic-a, kind capture, argv ["gradle","test"]. ` +
			"Expected peak 3.0 GiB, 2.5 CPU-s, run 1m0s, 0.0 cores; memory now 2.0 GiB; running 2m30s.",
		"Waiting (1), in queue order:",
		`- request req-2, ref cap-2, epic epic-b, kind capture, argv ["sleep","9"]. ` +
			"Expected unmeasured; waited 1m30s; reason memory.",
		"Host: pressure some avg10 0.25, memory 4.0 GiB available of 8.0 GiB, 1.5 of 4 CPUs busy.",
		"Gate slice: 512 MiB of 8.0 GiB memory, 12.5% of 4 CPUs (0.5 CPUs).",
		"Load: 150% of CPUs over one minute; memory 50% in use.",
		"Woken at 2026-11-30T12:00:00Z by behind forecast, check.",
		"- cap-1 of epic-a has run 2m30s, past its expected run of 1m0s",
		"Your last step decided: wait: kept the queue",
		"No notice of yours stands with the owner, so a tell alerts the owner.",
		"The failure ledger holds no fault you reported.",
		"Any choice may carry nextCheckSeconds.",
		"Any choice but tell may carry cleared,",
		"- reorder: requests,",
		"- cancel: capture,",
		"- ask: epic, briefs,",
		"- wait: keep the queue as it is.",
		"- tell: cause and words,",
		"- report: cause and words,",
	}
	at := 0
	for _, part := range parts {
		i := strings.Index(prompt[at:], part)
		if i < 0 {
			t.Fatalf("prompt lacks %q after offset %d:\n%s", part, at, prompt)
		}
		at += i + len(part)
	}
	// machine_history names the tool that reads a machine's readings, which the prompt names; it is not an epic's history.
	if strings.Contains(strings.ReplaceAll(strings.ToLower(prompt), "machine_history", ""), "history") {
		t.Errorf("prompt holds epic history:\n%s", prompt)
	}
}

// TestWardenBoardUnreadLoadSaysWhy checks that a load the host could not read is written as unread, with the reason,
// in place of a load.
func TestWardenBoardUnreadLoadSaysWhy(t *testing.T) {
	t.Parallel()
	prompt := WardenPrompt(wardenTestInput("read /proc/loadavg: no such file"))
	if !strings.Contains(prompt, "Load: not read: read /proc/loadavg: no such file.\n") {
		t.Errorf("prompt does not say the load is unread with its reason:\n%s", prompt)
	}
	if strings.Contains(prompt, "% of CPUs over one minute") {
		t.Errorf("prompt gives a load although it was not read:\n%s", prompt)
	}
}

// TestUnreadHostWaitBoardSaysSinceWhenAndWhy checks that a host whose state reads have failed is written with since when
// they have failed, for how long, and the last one's error, in place of its readings, and that a host not yet sampled
// says so.
func TestUnreadHostWaitBoardSaysSinceWhenAndWhy(t *testing.T) {
	t.Parallel()
	in := wardenTestInput("")
	at := in.Board.At
	in.Board.Sample = grants.HostSample{
		Host: "box", At: at, Unread: "agent does not serve op host-state", UnreadSince: at.Add(-45 * time.Minute),
	}
	prompt := WardenPrompt(in)
	want := "Host state not read: reads have failed since 2026-11-30T11:15:00Z, for 45m0s, the last with: " +
		"agent does not serve op host-state.\n"
	if !strings.Contains(prompt, want) {
		t.Errorf("prompt does not say since when the host is unread, and why, as %q:\n%s", want, prompt)
	}
	if strings.Contains(prompt, "Gate slice:") {
		t.Errorf("prompt gives the host's readings although they were not read:\n%s", prompt)
	}

	in.Board.Sample = grants.HostSample{}
	if prompt = WardenPrompt(in); !strings.Contains(prompt, "Host state not sampled yet.\n") {
		t.Errorf("prompt does not say the host is not sampled yet:\n%s", prompt)
	}
}

// TestUnreadHostWaitBoardShowsAdmitRuling checks that a request or run an admit ruling admitted says, on its board line,
// that it was admitted whatever room the engine counts, by whom and why.
func TestUnreadHostWaitBoardShowsAdmitRuling(t *testing.T) {
	t.Parallel()
	in := wardenTestInput("")
	admit := grants.AdmitRuling{Request: "req-2", Maker: "warden", Reason: "only its readings are missing"}
	in.Board.Waiting[0].Admit = admit
	in.Board.Running[0].Admit = admit
	prompt := WardenPrompt(in)
	for _, want := range []string{
		"running 2m30s; admitted whatever room the engine counts by warden: only its readings are missing.\n",
		"reason memory; admitted whatever room the engine counts by warden: only its readings are missing.\n",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
}

// TestWardenBoardSaysTheMachineARequestIsJudgedOn checks that a request judged on another machine than the board's
// host, such as a gate box, says so on its board line, with its cores when it is sized, so the warden reads that it
// waits for that machine and not for this host. A request judged on the board's own host says nothing more.
func TestWardenBoardSaysTheMachineARequestIsJudgedOn(t *testing.T) {
	t.Parallel()
	in := wardenTestInput("")
	sized := grants.Expectation{
		PeakBytes: 8 << 30, CPUUsec: 480_000_000, RunUsec: 60_000_000, WorkUsec: 20_000_000, Measured: true,
		Machine: "orrery-gate",
	}
	in.Board.Running[0].Expected = sized
	in.Board.Waiting[0].Expected = sized
	in.Board.Waiting[0].Reason = grants.WaitCores
	in.Board.Waiting = append(in.Board.Waiting, grants.BoardWait{
		Request: "req-3", Epic: "epic-b", Ref: "cap-3", Project: "/b", Kind: grants.KindCapture,
		Command: []string{"sleep", "9"}, Since: in.Board.At.Add(-30 * time.Second), Reason: grants.WaitNoReading,
		Expected: grants.Expectation{Machine: "orrery-gate"},
	}, grants.BoardWait{
		Request: "req-4", Epic: "epic-b", Ref: "cap-4", Project: "/b", Kind: grants.KindCapture,
		Command: []string{"sleep", "9"}, Since: in.Board.At.Add(-10 * time.Second), Reason: grants.WaitFreshReading,
		Expected: grants.Expectation{Machine: "box"},
	})
	prompt := WardenPrompt(in)
	const judged = "peak 8.0 GiB, 480.0 CPU-s, run 1m0s, 24.0 cores, judged on machine orrery-gate, not this host"
	for _, want := range []string{
		"Expected " + judged + "; memory now 2.0 GiB; running 2m30s.\n",
		"Expected " + judged + "; waited 1m30s; reason cores.\n",
		"Expected unmeasured, judged on machine orrery-gate, not this host; waited 30s; reason unsized with no reading.\n",
		"Expected unmeasured; waited 10s; reason awaiting a fresh reading.\n",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
}
