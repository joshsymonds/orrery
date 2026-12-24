package peer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/holder"
)

func self(t *testing.T) (caller, []process) {
	t.Helper()
	p, err := inspect(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	from := caller{uid: os.Getuid(), pid: p.pid, start: p.start}
	line, err := lineage(from)
	if err != nil {
		t.Fatal(err)
	}
	return from, line
}

func TestCallerIdentity(t *testing.T) {
	from, _ := self(t)
	foreign, replaced := from, from
	foreign.uid++
	replaced.start = "1"
	for _, tc := range []struct {
		name string
		from caller
		dir  string
		want error
	}{
		{"another user", foreign, t.TempDir(), errUser},
		{"pid taken over since the connection", replaced, t.TempDir(), errEnded},
		{"relative state directory", from, "state", errStateDir},
	} {
		ctx := context.WithValue(t.Context(), callerKey{}, tc.from)
		if err := Authorize(ctx, tc.dir, ""); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestHolderScope(t *testing.T) {
	const unit = "orrery-hold-step-1.a-0123456789abcdef.scope"
	for _, tc := range []struct{ cgroup, scope, session string }{
		{"0::/user.slice/app.slice/" + unit + "\n", unit, "step-1.a"},
		{"1:cpu:/x\n0::/app.slice/" + unit + "/tool\n", unit, "step-1.a"},
		{"0::/orrery-hold-outer-0123456789abcdef.scope/" + unit + "\n", unit, "step-1.a"},
		{"0::/user.slice/session-3.scope\n", "", ""},
		{"1:name=x:/" + unit + "\n", "", ""},
		{"0::/orrery-hold-.scope\n", "orrery-hold-.scope", ""},
	} {
		scope := holderScope(tc.cgroup)
		if scope != tc.scope || scope != "" && sessionOf(scope) != tc.session {
			t.Errorf("%q: got scope %q of session %q", tc.cgroup, scope, sessionOf(scope))
		}
	}
}

// A process keeps its scope when it leaves its session's line, so a scope decides alone against the owner and must
// agree with a role's line.
func TestScopeDecides(t *testing.T) {
	_, line := self(t)
	holders := t.TempDir()
	dir := filepath.Join(holders, "role")
	if err := holder.PrepareDir(dir); err != nil {
		t.Fatal(err)
	}
	pids := holder.Pids{Holder: 1, HolderStart: "x", Child: line[0].pid, ChildStart: line[0].start}
	if err := holder.WritePids(filepath.Join(dir, holder.PidsName), pids); err != nil {
		t.Fatal(err)
	}
	if err := authorizeRole(holders, "role", "orrery-hold-role-0123456789abcdef.scope", line); err != nil {
		t.Errorf("role in its own scope: %v", err)
	}
	other := "orrery-hold-other-0123456789abcdef.scope"
	if err := authorizeRole(holders, "role", other, line); !errors.Is(err, errClaim) {
		t.Errorf("role in another session's scope: %v", err)
	}
	if err := authorizeOwner(t.Context(), t.TempDir(), other, line[1:]); !errors.Is(err, errHeld) {
		t.Errorf("owner in a session's scope: %v", err)
	}
	if err := authorizeOwner(t.Context(), t.TempDir(), "", line[1:]); err != nil {
		t.Errorf("owner in no scope: %v", err)
	}
}

// A node starts sessions outside the controller's line and control group, so an orphan is also held against each
// running session. A process older than the session, or one beside a session that has ended, is not its orphan.
func TestOrphanOfAnotherLauncher(t *testing.T) {
	_, line := self(t)
	session, first := line[0], line[len(line)-1]
	orphan := process{pid: -1, session: -1, parent: first.pid, cgroup: session.cgroup, ticks: session.ticks}
	older := orphan
	older.ticks--
	for _, tc := range []struct {
		name string
		pids holder.Pids
		from process
		want error
	}{
		{"running holder", holder.Pids{Holder: session.pid, HolderStart: session.start}, orphan, errDetached},
		{"child of a killed holder", holder.Pids{Child: session.pid, ChildStart: session.start}, orphan, errDetached},
		{"older than the session", holder.Pids{Holder: session.pid, HolderStart: session.start}, older, nil},
		{"ended session", holder.Pids{Holder: session.pid, HolderStart: "1"}, orphan, nil},
	} {
		dir := t.TempDir()
		if err := holder.WritePids(filepath.Join(dir, holder.PidsName), tc.pids); err != nil {
			t.Fatal(err)
		}
		if err := independent(dir, []process{tc.from, first}); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
}
