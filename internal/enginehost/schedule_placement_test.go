package enginehost

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestSchedulePlacement(parent *testing.T) { //nolint:tparallel // Local schedules share one store and clock.
	parent.Parallel()
	local := newScheduleRig(parent)
	for _, tc := range []struct {
		name, defaultHost, caller, creator, projectHost, override, wantHost, reason string
	}{
		{"owner", otherHost, "", "", "", "", otherHost, "Schedule default"},
		{"local default", testHostName, "", "", "", "", testHostName, "Schedule default"},
		{"project", otherHost, "", "", testHostName, "", testHostName, "Schedule project"},
		{"override", otherHost, "", "", "", testHostName, testHostName, "Schedule override"},
		{"creator", otherHost, "", alphaSession, "", "", testHostName, "Schedule creator"},
		{"conversation", otherHost, alphaSession, "", "", "", testHostName, "Schedule creator"},
	} {
		parent.Run(tc.name, func(t *testing.T) {
			r := local
			if tc.wantHost == otherHost {
				r = newScheduleRig(t)
			} else {
				r.t, r.starter.t = t, t
			}
			before := len(r.starter.starts)
			due := r.clock.Now().Add(time.Hour)
			r.starter.placement = NewPlacement(PlacementConfig{Controller: testHostName, Default: tc.defaultHost})
			msg := &orreryv1.SchedulesCreateRequest{
				Title:   tc.name,
				Project: &orreryv1.ScheduleProject{Host: tc.projectHost, Dir: alphaDir},
				Creator: tc.creator, Timing: &orreryv1.ScheduleTiming{After: "1h"},
			}
			if tc.override != "" {
				msg.Overrides = &orreryv1.ScheduleOverrides{Host: proto.String(tc.override)}
			}
			made := r.create(tc.caller, msg)
			if made.GetProject().GetHost() != testHostName || made.GetEffective().GetHost() != tc.wantHost {
				t.Fatalf("project = %v, effective = %v", made.GetProject(), made.GetEffective())
			}
			r.starter.placement = nil
			r.restart()
			if tc.wantHost == otherHost {
				r.starter.away[otherHost] = true
				r.fire(due.Format(time.RFC3339))
				r.wantStarts(0, "default host away")
				if problem := r.get(made.GetId()).GetSchedule().GetProblem(); !strings.Contains(problem, otherHost) {
					t.Fatalf("problem = %q", problem)
				}
				delete(r.starter.away, otherHost)
			}
			r.fire(due.Add(time.Minute).Format(time.RFC3339))
			r.wantStarts(before+1, "due after restart")
			start := r.starter.starts[before]
			if start.Host != tc.wantHost || start.Dir != alphaDir || start.PlacementReason != tc.reason {
				t.Fatalf("start on %s in %s because %q, want %s because %q",
					start.Host, start.Dir, start.PlacementReason, tc.wantHost, tc.reason)
			}
		})
	}
}
