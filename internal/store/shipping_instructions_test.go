package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestShippingInstructions(t *testing.T) {
	ctx := context.Background()
	s := openEpicStore(t)
	row := fullEpic(claimEpic)
	row.Steerer = "steering"
	createEpic(t, s, row)
	createEpic(t, s, fullEpic("other"))
	owner := Maker{By: MakerOwner}
	steer := Maker{By: MakerConversation, Session: "steering"}
	now := time.Now().UTC().Truncate(time.Second)
	until := now.Add(time.Hour)
	updates := 0
	defer s.ListenEpicsChanged(func(ids []string) {
		updates++
		if len(ids) != 1 || ids[0] != claimEpic {
			t.Errorf("wake: %v", ids)
		}
	})()
	set := func(text string, expiry time.Time, who Maker) error {
		return s.SetShippingInstruction(ctx, claimEpic, text, expiry, who, now)
	}
	for _, maker := range []Maker{{}, {By: MakerOrreryd}, {By: MakerConversation, Session: "other"}} {
		if err := set("rush", until, maker); err == nil {
			t.Errorf("allowed %v", maker)
		}
	}
	if _, err := s.AnswerEpic(ctx, claimEpic, "shipping:9", "forged", owner, now); err == nil {
		t.Error("ordinary decision could impersonate a shipping instruction")
	}
	if err := set("stale", now, owner); err == nil {
		t.Error("accepted expired direction")
	}
	if updates != 0 {
		t.Fatalf("refusals woke %d", updates)
	}
	if err := set("ship alone", time.Time{}, steer); err != nil {
		t.Fatal(err)
	}
	if err := set("combine with next", until, owner); err != nil {
		t.Fatal(err)
	}
	if err := set("combine with next", until, owner); err != nil {
		t.Fatal(err)
	}
	if updates != 2 {
		t.Errorf("wakes = %d, want two distinct instructions", updates)
	}
	got, err := s.ShippingInstructions(ctx, claimEpic)
	if err != nil || !strings.Contains(got, "combine with next") || !strings.Contains(got, until.Format(time.RFC3339)) {
		t.Errorf("active = %q, %v", got, err)
	}
	if got, err = s.ShippingInstructions(ctx, "other"); err != nil || got != "" {
		t.Errorf("leaked to other change %q, %v", got, err)
	}
	if active, err := s.ShippingInstruction(ctx, claimEpic, until); err != nil || active.Text != "" {
		t.Errorf("expired or superseded instruction returned: %+v %v", active, err)
	}
	if err := set("", time.Time{}, steer); err != nil {
		t.Fatal(err)
	}
	if got, err = s.ShippingInstructions(ctx, claimEpic); err != nil || got != "" {
		t.Errorf("cleared = %q, %v", got, err)
	}
	if updates != 3 {
		t.Errorf("wakes after clearing %d", updates)
	}
}
