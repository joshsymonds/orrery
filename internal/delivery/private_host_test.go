package delivery

import (
	"strings"
	"testing"
)

func TestPrivateHostOwnerRestriction(t *testing.T) {
	f := newPolicyFixture(t)
	ctx := t.Context()
	h := schedulerBuilder()
	h.Membership = "original"
	if err := f.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	p := projectNames(map[string]string{"atlas": "/Atlas"})
	const words = "Prefer builder for Atlas and keep private inputs there."
	f.Scheduler = scriptedScheduling(
		`{"action":"prefer","host":"builder","project":"Atlas","intent":"` + words + `","privateOnly":true}`,
	)
	d, err := f.newSchedulingDecision(ctx, "bind", words, "", "", p)
	if err != nil || d.Change == nil {
		t.Fatal(err, d.Reply)
	}
	if err = f.applySchedulerDecision(ctx, "bind", &d); err != nil {
		t.Fatal(err)
	}
	c := f.restarted()
	for _, decision := range []schedulerDecision{d, {}} {
		reply, failure := c.schedulerReadback(ctx, p, decision)
		if failure != nil || !strings.Contains(reply, "private inputs to builder") ||
			!strings.Contains(reply, "direct and scheduled commands") {
			t.Error(reply, failure)
		}
	}
	if c.checkPrivateHost(ctx, "atlas", "other") == nil || c.checkPrivateHost(ctx, "other", "other") != nil ||
		c.checkPrivateHost(ctx, "atlas", "builder") != nil {
		t.Fatal("restriction lost or applied to another project")
	}
	h.Membership = "replacement"
	if err = c.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	if c.checkPrivateHost(ctx, "atlas", "builder") == nil {
		t.Fatal("private inputs redirected to replacement")
	}
}
