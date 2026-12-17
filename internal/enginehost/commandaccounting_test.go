package enginehost

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/grants"
)

func TestAccountingResult(t *testing.T) {
	f, s, id := asyncFixture(t)
	ctx := t.Context()
	course := r4Course(t, f.store, grants.KindCommand, id, "")
	r4Check(t, course.run.signals.begin(ctx, grants.Grant{ID: "grant"}, commandStartTime()))
	r4Check(t, course.run.signals.finish(ctx, r4Measured(), r4Fail, commandStartTime()))
	reply, err := s.ReadCommand(ctx, commandRead(id, commandStartStep, false))
	r4Check(t, err)
	b, err := protojson.Marshal(reply.Msg)
	r4Check(t, err)
	if !strings.Contains(string(b), "accounting") || !strings.Contains(string(b), "cpuUsec") ||
		strings.Contains(string(b), "private-device") ||
		strings.Contains(string(b), commandStartStep) {
		t.Fatalf("missing or unsafe physical accounting: %s", b)
	}
}
