package store

import (
	"context"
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
	got, err := s.ShippingInstruction(ctx, claimEpic, now)
	if err != nil || got.Text != "combine with next" || got.Until != until.Format(time.RFC3339) {
		t.Errorf("active = %q, %v", got, err)
	}
	if got, err = s.ShippingInstruction(ctx, "other", now); err != nil || got.Text != "" {
		t.Errorf("leaked to other change %q, %v", got, err)
	}
	if active, err := s.ShippingInstruction(ctx, claimEpic, until); err != nil || active.Text != "" {
		t.Errorf("expired or superseded instruction returned: %+v %v", active, err)
	}
	if err := set("", time.Time{}, steer); err != nil {
		t.Fatal(err)
	}
	if got, err = s.ShippingInstruction(ctx, claimEpic, now); err != nil || got.Text != "" {
		t.Errorf("cleared = %q, %v", got, err)
	}
	if updates != 3 {
		t.Errorf("wakes after clearing %d", updates)
	}
}

func TestShippingInstructionsRespectPublication(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	at := epicCreated()
	owner := Maker{By: MakerOwner}
	set := func(text string) error {
		return s.SetShippingInstruction(ctx, claimEpic, text, time.Time{}, owner, at)
	}
	if err := s.PauseEpic(ctx, claimEpic, owner, at); err != nil {
		t.Fatal(err)
	}
	if err := set("combine with next"); err != nil {
		t.Fatal(err)
	}
	if paused, _ := epicFlags(t, s); paused != 1 {
		t.Fatal("instruction lifted the owner pause")
	}
	run := ReleaseRun{Part: ReleasePartStep, Position: 1, Attempt: 1, Passed: true, At: at}
	if err := s.RecordRelease(ctx, claimEpic, run); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"rush", ""} {
		if err := set(text); err == nil {
			t.Errorf("accepted %q after first effect", text)
		}
	}
	if d, err := s.ShippingInstruction(ctx, claimEpic, at); err != nil || d.Text != "" {
		t.Errorf("direction still active after first effect: %v %v", d, err)
	}
	if err := s.RecordRelease(ctx, claimEpic, ReleaseRun{Part: ReleasePartReplan, Attempt: 1, At: at}); err != nil {
		t.Fatal(err)
	}
	if err := set("new plan"); err != nil {
		t.Errorf("prior publication blocked a new plan: %v", err)
	}
}
