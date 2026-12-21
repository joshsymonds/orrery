package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/node"
)

// lossFakeHaiku is a haikuCaller that answers its one call with reply and err, and records the schema and input of each
// call in order.
type lossFakeHaiku struct {
	reply json.RawMessage
	err   error

	schemas []string
	inputs  []string
}

// Call records the call and answers it with the fake's reply and error.
func (h *lossFakeHaiku) Call(_ context.Context, schema, input string) (json.RawMessage, error) {
	h.schemas = append(h.schemas, schema)
	h.inputs = append(h.inputs, input)
	return h.reply, h.err
}

// lossTestFacts are the facts of a lost session the tests judge: its host's load and memory, and a transcript tail of
// two messages.
func lossTestFacts() LossFacts {
	return LossFacts{
		Session: "sess-7",
		Host:    "rack-2",
		Ended:   "exit status 137; stderr: Killed",
		Load:    node.Load{LoadPercent: 42.5, MemoryPercent: 63.5},
		Tail:    []string{"the build passed", "now run the tests"},
	}
}

// TestLostRecoversHaikuJudgeParses judges a lost session under a fake reply of each of the three choices. Each verdict
// carries its choice, the bounds the reply gave and its reason, and the input the call sent names the facts and the
// three choices.
func TestLostRecoversHaikuJudgeParses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		reply string
		want  LossVerdict
	}{
		{
			name:  "resume now",
			reply: `{"choice":"resume_now","reason":"the host restarted cleanly"}`,
			want:  LossVerdict{Choice: LossResumeNow, Reason: "the host restarted cleanly"},
		},
		{
			name:  "resume when room",
			reply: `{"choice":"resume_when_room","maxLoadPercent":80,"maxMemoryPercent":75.5,"reason":"the host is busy"}`,
			want: LossVerdict{
				Choice: LossResumeWhenRoom, MaxLoadPercent: 80, MaxMemoryPercent: 75.5, Reason: "the host is busy",
			},
		},
		{
			name:  "tell owner",
			reply: `{"choice":"tell_owner","reason":"nothing on the machine explains the loss"}`,
			want:  LossVerdict{Choice: LossTellOwner, Reason: "nothing on the machine explains the loss"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake := &lossFakeHaiku{reply: json.RawMessage(tt.reply)}
			facts := lossTestFacts()
			got, err := NewLossJudge(fake).JudgeLoss(t.Context(), facts)
			if err != nil {
				t.Fatalf("JudgeLoss: %v", err)
			}
			if got != tt.want {
				t.Errorf("verdict = %+v, want %+v", got, tt.want)
			}
			if len(fake.inputs) != 1 {
				t.Fatalf("calls = %d, want 1", len(fake.inputs))
			}
			input := fake.inputs[0]
			for _, fact := range []string{
				facts.Session, facts.Host, facts.Ended, "Host load: 42.5% of its CPUs, memory 63.5% in use",
				"the build passed", "now run the tests",
				"resume_now", "resume_when_room", "tell_owner",
			} {
				if !strings.Contains(input, fact) {
					t.Errorf("input does not name %q:\n%s", fact, input)
				}
			}
		})
	}
}

// TestLostRecoversHaikuJudgeRejectsBadReply judges a lost session under replies that are not a verdict, and under a
// call that fails. Each is an error.
func TestLostRecoversHaikuJudgeRejectsBadReply(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		reply string
		err   error
	}{
		{name: "extraneous load", reply: `{"choice":"resume_now","maxLoadPercent":0,"reason":"retry"}`},
		{name: "extraneous memory", reply: `{"choice":"tell_owner","maxMemoryPercent":75,"reason":"unclear"}`},
		{name: "blank reason", reply: `{"choice":"tell_owner","reason":" "}`},
		{name: "malformed json", reply: `{"choice":"resume_now"`},
		{name: "not an object", reply: `"resume_now"`},
		{name: "unknown choice", reply: `{"choice":"restart_host","reason":"x"}`},
		{name: "resume when room with no bounds", reply: `{"choice":"resume_when_room","reason":"x"}`},
		{
			name:  "resume when room with no memory bound",
			reply: `{"choice":"resume_when_room","maxLoadPercent":80,"reason":"x"}`,
		},
		{
			name:  "negative bound",
			reply: `{"choice":"resume_when_room","maxLoadPercent":-1,"maxMemoryPercent":75,"reason":"x"}`,
		},
		{name: "call fails", err: errors.New("claude run failed")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake := &lossFakeHaiku{reply: json.RawMessage(tt.reply), err: tt.err}
			if got, err := NewLossJudge(fake).JudgeLoss(t.Context(), lossTestFacts()); err == nil {
				t.Errorf("JudgeLoss = %+v, want an error", got)
			}
		})
	}
}
