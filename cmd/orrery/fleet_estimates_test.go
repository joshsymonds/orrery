package main

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR4_CommandRun(t *testing.T) {
	for _, tc := range []struct {
		name, flags string
		want        *fleetv1.FleetDimensions
	}{
		{"cold", "--cores 1.5 --memory 900", &fleetv1.FleetDimensions{CpuCores: proto.Float64(1.5), RamBytes: proto.Int64(900)}},
		{"over", "--cores 3", &fleetv1.FleetDimensions{CpuCores: proto.Float64(3)}},
		{"under", "--cores 1", &fleetv1.FleetDimensions{CpuCores: proto.Float64(1)}},
		{"omitted", "", nil},
		{"zero", "--cores 0 --gpus 0 --memory 0 --vram 0", &fleetv1.FleetDimensions{CpuCores: proto.Float64(0), RamBytes: proto.Int64(0), GpuCount: proto.Int64(0), VramBytes: proto.Int64(0)}},
		{"partial", "--vram 500", &fleetv1.FleetDimensions{VramBytes: proto.Int64(500)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			end := endedEvent(v1.CommandEndState_COMMAND_END_STATE_EXITED, 7, "")
			pair := &fleetv1.FleetFeedback{
				Submitted: tc.want,
				Actual:    &fleetv1.FleetDimensions{CpuCores: proto.Float64(2)},
				Outcome:   fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED,
			}
			if tc.want != nil && tc.want.CpuCores != nil {
				pair.SignedError = &fleetv1.FleetDimensions{CpuCores: proto.Float64(2 - tc.want.GetCpuCores())}
			}
			end.GetEnded().Feedback = pair
			fake := newFakeCommands(
				"c9",
				fakeWatch{
					events: []*v1.WatchCommandResponse{outputEvent(v1.CommandStream_COMMAND_STREAM_STDOUT, 0, "ok")},
					cut:    true,
				},
				fakeWatch{events: []*v1.WatchCommandResponse{end}},
			)
			if tc.name != "cold" {
				fake.prior = []*fleetv1.FleetFeedback{
					{Outcome: fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED, Actual: pair.Actual},
				}
			}
			args := append([]string{"command", "run", "--limit", "5"}, strings.Fields(tc.flags)...)
			result := <-startCommandVerb(
				newCommandClock(),
				serveCommands(t, fake),
				append(args, "--", "/bin/tool", "--gpus", "-1")...)
			if len(fake.received()) != 1 || !proto.Equal(fake.submissions[0], tc.want) || result.code != 7 ||
				result.stdout != "ok" ||
				!strings.Contains(result.stderr, "actual [2 cores] error (actual-submitted)") ||
				strings.Contains(result.stderr, "orrery: prior") != (tc.name != "cold") {
				t.Fatalf("submission %v, result %+v", fake.submissions, result)
			}
			if tc.name == "over" && !strings.Contains(result.stderr, "[-1 cores]") ||
				tc.name == "under" && !strings.Contains(result.stderr, "[1 cores]") {
				t.Fatal(result.stderr)
			}
			t.Log(result.stderr)
		})
	}
	for _, invalid := range []string{"--cores NaN", "--cores Inf", "--cores 1e200", "--cores -0.1", "--memory -1", "--vram 9223372036854775808", "--gpus 0.5", "--cores 1 --cores 2"} {
		if _, err := parseCommandRun(strings.Fields("--limit 5 " + invalid + " -- x")); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	t.Log("invalid, negative, fractional device and overflow refused; replay preserved stdout and exit 7")
}
