package enginehost

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// unreadWardenTest returns a warden test whose host box cannot be read and takes no work: its last sample failed ten
// minutes ago, req-1 waits on its unread state, and a step started on box is refused. The rest of the board is
// newWardenTest's.
func unreadWardenTest(t *testing.T) (*Warden, *wardenTestFakes) {
	t.Helper()
	w, f := newWardenTest(t)
	at := wardenTestTime()
	f.broker.sample = grants.HostSample{
		Host: "box", At: at, Unread: "fleethost: host box has sent no health", UnreadSince: at.Add(-10 * time.Minute),
	}
	f.broker.waiting[0].Reason = grants.WaitHostUnread
	f.steps.refused["box"] = errors.New("the host is not ready to take work")
	return w, f
}

// unreadAdmitReturn is the return of a warden step that admits req-1 without box's readings.
const unreadAdmitReturn = `{"status":"done","choice":"admit","requests":["req-1"],` +
	`"reason":"box runs work; only its readings are missing"}`

// TestUnreadHostWaitWardenStartsOnControllerAndAdmits checks that a warden woken for a request waiting on its host's
// unread state starts, though that host takes no work: its step runs on the controller in the warden's home, never on
// the host it judges, its prompt says since when the host is unread and offers admit, and the admit it returns is
// carried out on the broker with the warden as its maker and the step's reason.
func TestUnreadHostWaitWardenStartsOnControllerAndAdmits(t *testing.T) {
	t.Parallel()
	w, f := unreadWardenTest(t)
	f.steps.queue(wardenDoneRow(unreadAdmitReturn))
	w.Wake(t.Context(), wardenTestWake(grants.WakeHostUnread,
		"host unread on box: reads of its state have failed for 10m0s; request req-1 has waited 2m0s"))
	w.drives.Wait()

	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d warden steps started, want 1", len(started))
	}
	checkWardenStart(t, started[0], unreadAdmitReturn)
	for _, want := range []string{
		"Host state not read: reads have failed since 2026-11-30T11:50:00Z, for 10m0s, the last with: " +
			"fleethost: host box has sent no health.",
		"Woken at 2026-11-30T12:00:00Z by host unread.",
		"- admit: requests, the ids of waiting requests, and reason.",
	} {
		if !strings.Contains(started[0].Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, started[0].Prompt)
		}
	}
	want := []grants.AdmitRuling{{
		Request: "req-1", Maker: WardenMaker, Reason: "box runs work; only its readings are missing",
	}}
	if got := f.broker.admitted(); !reflect.DeepEqual(got, want) {
		t.Errorf("admit rulings = %+v, want %+v", got, want)
	}
	if got := f.effects(); !reflect.DeepEqual(got, wardenEffects{queue: wardenTestQueue()}) {
		t.Errorf("effects = %+v, want only the queue as it was", got)
	}
}

// TestUnreadHostWaitAdmitReturnCheck checks the return check of an admit: it names requests waiting on the host, each
// with a wait an admit waives, whether the host's unread state or its counted memory, and never its pool's members,
// and it gives a reason.
func TestUnreadHostWaitAdmitReturnCheck(t *testing.T) {
	t.Parallel()
	w, f := unreadWardenTest(t)
	f.broker.waiting[2].Reason = grants.WaitMembers
	f.steps.queue(wardenDoneRow(`{"status":"done","choice":"wait","reason":"r"}`))
	w.Wake(t.Context(), wardenTestWake(grants.WakeHostUnread, "host unread on box"))
	w.drives.Wait()
	check := f.steps.stepStarts()[0].ReturnCheck
	tests := []struct {
		name   string
		result string
		want   string
	}{
		{"names no request", `{"status":"done","choice":"admit","reason":"r"}`, "admit names no requests"},
		{
			"names a request not waiting", `{"status":"done","choice":"admit","requests":["req-9"],"reason":"r"}`,
			"request req-9 is not waiting on host box",
		},
		{
			"names a request waiting on members",
			`{"status":"done","choice":"admit","requests":["req-1","req-3"],"reason":"r"}`,
			"request req-3 waits on members, which admit does not waive",
		},
		{"gives no reason", `{"status":"done","choice":"admit","requests":["req-1"]}`, "admit gives no reason"},
		{"sound admit", unreadAdmitReturn, ""},
		{
			"sound admit of a list, one waiting on memory",
			`{"status":"done","choice":"admit","requests":["req-1","req-2"],"reason":"r"}`, "",
		},
	}
	for _, tt := range tests {
		failures := check(t.Context(), json.RawMessage(tt.result))
		if tt.want == "" {
			if len(failures) != 0 {
				t.Errorf("%s: return check refuses %s: %v", tt.name, tt.result, failures)
			}
			continue
		}
		if !slices.ContainsFunc(failures, func(line string) bool { return strings.Contains(line, tt.want) }) {
			t.Errorf("%s: return check of %s = %v, want a line with %q", tt.name, tt.result, failures, tt.want)
		}
	}
}

// TestUnreadHostWaitAdmitRefusedIsOutcome checks that an admit the broker refuses is the outcome the host's next step is
// told, and changes nothing.
func TestUnreadHostWaitAdmitRefusedIsOutcome(t *testing.T) {
	t.Parallel()
	w, f := unreadWardenTest(t)
	f.broker.refuse = grants.ErrNotWaiting
	f.steps.queue(wardenDoneRow(unreadAdmitReturn))
	w.Wake(t.Context(), wardenTestWake(grants.WakeHostUnread, "host unread on box"))
	w.drives.Wait()
	f.steps.queue(wardenDoneRow(`{"status":"done","choice":"wait","reason":"r"}`))
	w.Wake(t.Context(), wardenTestWake(grants.WakeHostUnread, "host unread on box"))
	w.drives.Wait()
	started := f.steps.stepStarts()
	if len(started) != 2 {
		t.Fatalf("%d warden steps started, want 2", len(started))
	}
	if want := "Your last step decided: admit refused: " + grants.ErrNotWaiting.Error(); !strings.Contains(
		started[1].Prompt, want) {
		t.Errorf("second prompt lacks %q:\n%s", want, started[1].Prompt)
	}
	if got := f.broker.admitted(); len(got) != 0 {
		t.Errorf("admit rulings = %+v, want none", got)
	}
}

// TestUnreadHostWaitWardenHomeHoldsOneCommit checks the warden's home: WardenHome makes a missing directory a repository
// whose HEAD names a commit, and a second call leaves it as it is.
func TestUnreadHostWaitWardenHomeHoldsOneCommit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	host := hostexec.NewLocal()
	dir := filepath.Join(t.TempDir(), "state", "warden")
	home, err := WardenHome(ctx, host, dir)
	if err != nil || home != dir {
		t.Fatalf("WardenHome = %q, %v; want %q", home, err, dir)
	}
	first, err := stepGitResolve(ctx, host, dir, "HEAD")
	if err != nil {
		t.Fatalf("HEAD of the warden's home: %v", err)
	}
	if _, err = WardenHome(ctx, host, dir); err != nil {
		t.Fatalf("second WardenHome: %v", err)
	}
	second, err := stepGitResolve(ctx, host, dir, "HEAD")
	if err != nil || second != first {
		t.Fatalf("HEAD after a second WardenHome = %q, %v; want %q, unchanged", second, err, first)
	}
}
