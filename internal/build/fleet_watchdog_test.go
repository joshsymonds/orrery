package build

import (
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFleetR5_WatchdogContext(t *testing.T) {
	for _, count := range []int{40, 400} {
		run := pulseRunWith(pulsePicture())
		machine := run.Run.Machine
		sample := &fleetv1.FleetSample{
			Source:            "controlled",
			Observed:          timestamppb.New(excNow()),
			Capacity:          &fleetv1.FleetDimensions{CpuCores: proto.Float64(8)},
			AvailableRamBytes: proto.Int64(4096),
			Cpu:               &fleetv1.FleetPressure{SomeAvg10: proto.Float64(1.5)},
		}
		key := fleet.AttemptKey{GrantID: run.Run.Grant, RequestID: "req-focus", AttemptID: "a-now"}
		cut := grants.SignalSnapshot{
			ID:       "watch-cut",
			At:       excNow(),
			Running:  []grants.BoardRun{run.Run},
			Machines: []grants.FleetBoardMachine{{Name: machine}},
			Samples:  map[string]*fleetv1.FleetSample{machine: sample},
			Attempts: map[string]fleet.AttemptKey{key.GrantID: key},
			Pending: []*fleetv1.FleetRecord{
				{
					RequestId: key.RequestID,
					RecordId:  "hold-1",
					Body: &fleetv1.FleetRecord_Hold{
						Hold: &fleetv1.FleetHold{Explanation: "pending receipt", NextLookId: "look-1"},
					},
				},
				{RequestId: "other", RecordId: "private-other"},
			},
		}
		const secret = "ghp_ZYXWVUTSRQPONMLKJIHGFEDC"
		script := secret + strings.Repeat(" run expensive work", 1000)
		run.Run.Command = []string{"sh", "--password", "private value", script}
		run.Newest = script
		// One oversized key line already exceeds the output budget. Keep the
		// 40/400 long commands on the queue without copying them all into output.
		run.KeyLines = append(run.KeyLines, script, "omitted-output-marker")
		run.RulingsMore = count - 5
		for i := range count {
			cut.Waiting = append(
				cut.Waiting,
				grants.BoardWait{
					Request: fmt.Sprintf("other-%d", i),
					Reason:  "private-other",
					Command: []string{script},
				},
			)
			if i < 5 {
				run.Rulings = append(
					run.Rulings,
					store.RunRuling{
						Grant:  key.GrantID,
						At:     excNow(),
						Choice: "let_run",
						Reason: fmt.Sprintf("progress-%d %s", i, script),
					},
				)
			}
		}
		run.Preview = enginehost.WatchdogPreview(t.Context(), &cut, machine, key.GrantID)
		prompt := rulingMemoryPrompt(t, run)
		if len(prompt) > 26<<10 || strings.Contains(prompt, secret) || strings.Contains(prompt, "private") ||
			strings.Contains(prompt, "omitted-output-marker") ||
			strings.Contains(prompt, strings.Repeat(" run expensive work", 12)) {
			t.Fatalf("watchdog unsafe or unbounded (%d)", len(prompt))
		}
		for _, part := range []string{"2026-12-12",
			"The work should always go to warden: warden should rule whether something is in or out.",
			"2026-12-11",
			"Keeping prompts and context sizes small, with querying tools if the model wants to dig in further.",
			"Judge progress from the pulse before the run's age.",
			"nix-daemon",
			"A stall is how long the run has gone with no progress.",
			"4m10s",
			"holder.test",
			"watch-cut",
			fmt.Sprintf("%d rows, %d omitted", count+1, count), "source=controlled",
			"available RAM=4096",
			"cpu=1.5",
			"active task handoff T3",
			"pending receipt next=look-1",
			"Cost: unknown",
			"[redacted]",
			"progress-4",
			fmt.Sprintf("%d more rulings", count-5),
			fmt.Sprintf(`command_metrics with {"grant":%q}`, key.GrantID),
			fmt.Sprintf(`run_estimates {"grant":%q}`, key.GrantID),
			fmt.Sprintf(`warden_board {"grant":%q}`, key.GrantID),
			fmt.Sprintf(`warden_board {"request":"req-focus","grant":%q,"part":"argv"}`, key.GrantID),
			"Offered:"} {
			if !strings.Contains(prompt, part) {
				t.Fatalf("missing %q", part)
			}
		}
		if run.Preview.Next.Grant != key.GrantID ||
			cut.Attempts[run.Preview.Next.Grant].RequestID != run.Preview.Board.Entries[0].Request {
			t.Fatal("links do not resolve to controlled attempt")
		}
		t.Logf(
			"watchdog %d scripts: %d bytes, %d rows/%d omitted, 5 rulings/%d omitted; 2026-12-12 Warden + 2026-12-11 small context with pulse 4m10s, daemon and stall guidance; controlled pressure, pending hold, T3 handoff; redacted, linked warden_board, command_metrics and run_estimates {\"grant\":%q} -> req-focus, no unrelated detail",
			count,
			len(prompt),
			count+1,
			count,
			count-5,
			key.GrantID,
		)
	}
}
