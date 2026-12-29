package delivery

import (
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// WakeDesign reads the stored revision without running the Candidate's check.
func newWakeDesignFixture(t *testing.T) *checkFixture {
	t.Helper()
	t.Parallel()
	return seedCheckFixture(t, t.TempDir(), "fixed-revision", "", nil)
}

func TestWakeDesign(t *testing.T) {
	f := newWakeDesignFixture(t)
	ctx := t.Context()
	s := f.state(t)
	s.record.Conversation, s.DirectorSession = "origin", "origin"
	s.agreement().AuthorizeWork = true
	save := func() {
		t.Helper()
		if err := f.save(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	save()
	read := func(wantMandatory bool) string {
		t.Helper()
		key, allowed, mandatory, err := f.WakeDesign(ctx, "origin", s.id)
		if err != nil || !allowed || key == "" || mandatory != wantMandatory {
			t.Fatalf("key %q allowed %v mandatory %v want %v, err %v", key, allowed, mandatory, wantMandatory, err)
		}
		return key
	}

	initial := read(false)
	s.notify("engineer", "review", "check complete")
	f.history(s, "origin", "note", "note", "checking later", subject(designKind, s.id))
	s.Waits = append(s.Waits, &v1.Dependency{Recipient: "origin", Reason: &v1.Signal{Event: "later"}})
	save()
	if read(false) != initial {
		t.Fatal("other notices, notes or registering a wait woke the Director")
	}

	s.Observations = append(s.Observations, &v1.Observation{Id: "observed", Actor: "engineer"})
	save()
	observed := read(false)
	if observed == initial {
		t.Fatal("missed new evidence")
	}

	s.Changes[0].Phase = accepted
	s.direct("fixed", "accepted", "base")
	save()
	acceptedKey := read(true)
	if acceptedKey == observed {
		t.Fatal("missed acceptance")
	}
	n := s.Notices[len(s.Notices)-1]
	if err := f.recordDirectorNotice(ctx, s.id, s.Generation, n.Id, "origin"); err != nil {
		t.Fatal(err)
	}
	s = f.state(t)
	if read(true) != acceptedKey {
		t.Fatal("recording delivery changed the wake")
	}
	if err := s.acknowledge("origin", n.Id); err != nil {
		t.Fatal(err)
	}
	save()
	if read(true) != acceptedKey {
		t.Fatal("acknowledging delivery changed the wake")
	}
	s.Findings = append(s.Findings, &v1.Finding{Id: "later", Actor: "engineer"})
	save()
	if read(false) == acceptedKey {
		t.Fatal("earlier notice swallowed a later Finding")
	}
}

func TestWakeDesignPausedMessage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		laterEvidence bool
		wantMandatory bool
	}{
		{name: "message alone", wantMandatory: true},
		{name: "later evidence", laterEvidence: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWakeDesignFixture(t)
			ctx := t.Context()
			s := f.state(t)
			s.DirectorSession = "origin"
			s.agreement().AuthorizeWork = true
			save := func() {
				t.Helper()
				if err := f.save(ctx, s); err != nil {
					t.Fatal(err)
				}
			}
			save()
			initial, allowed, mandatory, err := f.WakeDesign(ctx, "origin", s.id)
			if err != nil || !allowed || mandatory {
				t.Fatal(initial, allowed, mandatory, err)
			}
			if err := s.execution(paused); err != nil {
				t.Fatal(err)
			}
			var kicks int
			f.DesignChanged = func() { kicks++ }
			save()
			if kicks != 1 {
				t.Fatal("missed pause", kicks)
			}
			if err := s.message("message", "Check the publication plan"); err != nil {
				t.Fatal(err)
			}
			save()
			if tc.laterEvidence {
				s.Observations = append(s.Observations, &v1.Observation{Id: "later", Actor: "engineer"})
				save()
			}
			key, allowed, mandatory, err := f.WakeDesign(ctx, "origin", s.id)
			if connect.CodeOf(err) != connect.CodeFailedPrecondition || key != "" || allowed || mandatory {
				t.Fatal("progress exposed during pause", key, allowed, mandatory, err)
			}
			if kicks != 1 {
				t.Fatal("progress triggered a callback during pause", kicks)
			}

			f.Controller = New(f.db, nil, t.TempDir(), f.host, f.log, nil)
			s = f.state(t)
			if err := s.execution(active); err != nil {
				t.Fatal(err)
			}
			save()
			key, allowed, mandatory, err = f.WakeDesign(ctx, "origin", s.id)
			if err != nil || !allowed || key == "" || key == initial || mandatory != tc.wantMandatory {
				t.Fatal("wrong notice coverage on resume", key, allowed, mandatory, err)
			}
		})
	}
}

func TestWakeDesignPublicationRevocation(t *testing.T) {
	f := newWakeDesignFixture(t)
	ctx := t.Context()
	s := f.state(t)
	s.DirectorSession = "origin"
	s.agreement().AuthorizeWork = true
	s.agreement().Destinations = []string{"app"}
	s.direct("fixed", "accepted", "base")
	var kicks int
	f.DesignChanged = func() { kicks++ }
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	before, allowed, mandatory, err := f.WakeDesign(ctx, "origin", s.id)
	if err != nil || !allowed || !mandatory {
		t.Fatal(before, allowed, mandatory, err)
	}

	kicks = 0
	revoke := &v1.PublicationGrant{Candidate: "fixed", Destinations: []string{"app"}, Revoke: true}
	if err := s.grant(ctx, "revoke", revoke, f.now()); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	after, allowed, mandatory, err := f.WakeDesign(ctx, "origin", s.id)
	if err != nil || !allowed || mandatory || after == "" || after == before || kicks != 1 {
		t.Fatal("missed publication revocation", after, allowed, mandatory, err, kicks)
	}
}

func TestWakeDesignAuthority(t *testing.T) {
	f := newWakeDesignFixture(t)
	s := f.state(t)
	ctx := t.Context()
	deniedRead := func(actor, design string) {
		t.Helper()
		key, allowed, mandatory, err := f.WakeDesign(ctx, actor, design)
		if err != nil || key != "" || allowed || mandatory {
			t.Fatalf("%q on %q got %q %v %v %v", actor, design, key, allowed, mandatory, err)
		}
	}
	deniedRead("", s.id)
	deniedRead("origin", "absent")
	deniedRead("origin", "reserved/id")
	s.agreement().AuthorizeWork = true
	s.DirectorSession = "origin"
	s.Invocations[0].Generation = s.Generation
	save := func() {
		t.Helper()
		if err := f.save(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	save()
	deniedRead("engineer", s.id)
	deniedRead("other", s.id)
	s.DirectorSession = "other"
	save()
	deniedRead("origin", s.id)
	s.Execution = paused
	save()
	deniedRead("origin", s.id)
	key, allowed, mandatory, err := f.WakeDesign(ctx, "other", s.id)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || key != "" || allowed || mandatory {
		t.Fatalf("paused Director got %q %v %v %v", key, allowed, mandatory, err)
	}
	s.Delivered = &v1.Fulfillment{}
	save()
	deniedRead("other", s.id)
	s.Execution, s.Delivered = active, &v1.Fulfillment{}
	save()
	deniedRead("other", s.id)
}

func TestWakeDesignCommit(t *testing.T) {
	f := newWakeDesignFixture(t)
	ctx := t.Context()
	s := f.state(t)
	s.DirectorSession = "origin"
	s.agreement().AuthorizeWork = true
	var kicks int
	f.DesignChanged = func() { kicks++ }
	save := func(want int) {
		t.Helper()
		if err := f.save(ctx, s); err != nil {
			t.Fatal(err)
		}
		if kicks != want {
			t.Fatalf("got %d kicks, want %d", kicks, want)
		}
	}
	save(1)
	stale := f.state(t)
	s.Invocations[0].Host = "other"
	s.Placement = &v1.DesignPlacement{Status: "started"}
	save(1)
	stale.Changes[0].Revision = "uncommitted"
	if err := f.save(ctx, stale); err == nil || kicks != 1 {
		t.Fatal("conflicting write published progress", err, kicks)
	}

	s.direct("question", "owner message", "base")
	save(2)
	key, allowed, mandatory, err := f.WakeDesign(ctx, "origin", s.id)
	if err != nil || !allowed || !mandatory {
		t.Fatal("missed mandatory prompt", key, allowed, mandatory, err)
	}
	s.Notices[0].DeliveredTo = "origin"
	save(2)
	s.Changes[0].Revision = "contribution"
	save(3)
	next, allowed, mandatory, err := f.WakeDesign(ctx, "origin", s.id)
	if err != nil || !allowed || mandatory || next == key {
		t.Fatal("unacknowledged notice covered unrelated work", next, allowed, mandatory, err)
	}

	// The first commit after a restart can revoke a recovered wait.
	f.Controller = New(f.db, nil, t.TempDir(), f.host, f.log, nil)
	f.DesignChanged = func() { kicks++ }
	s = f.state(t)
	s.Delivered = &v1.Fulfillment{}
	save(4)
}
