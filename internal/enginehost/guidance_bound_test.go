package enginehost

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// silentHostName is the name of the host that does not answer in the bound tests.
const silentHostName = "silent"

// silentHostBound is the bound the bound tests give a guidance read or a resolution. It is long enough that the
// answering host's git calls finish within it, and the silent host's calls run into it.
const silentHostBound = 5 * time.Second

// silentHost is a host that wraps the local host, and whose Git blocks until its context is done, as a host that does
// not answer does. Each Git call is counted.
type silentHost struct {
	hostexec.Host
	calls atomic.Int32
}

// Git counts the call and blocks until ctx is done, then returns its error.
func (h *silentHost) Git(ctx context.Context, _ hostexec.GitCall) ([]byte, error) {
	h.calls.Add(1)
	<-ctx.Done()
	return nil, ctx.Err()
}

// silentHosts resolves the silent host's name to silent, and every other name to the local host.
type silentHosts struct {
	silent *silentHost
	local  hostexec.Host
}

// Host returns the silent host for its name, and the local host for any other.
func (h silentHosts) Host(name string) (hostexec.Host, error) {
	if name == silentHostName {
		return h.silent, nil
	}
	return h.local, nil
}

// newSilentHosts returns the hosts of the bound tests: silentHostName is silent, and every other name is local.
func newSilentHosts() silentHosts {
	return silentHosts{silent: &silentHost{Host: hostexec.NewLocal()}, local: hostexec.NewLocal()}
}

// newSilentHostFixture returns a guidance fixture whose Steps resolves silentHostName to a silent host, and bounds each
// guidance read by silentHostBound.
func newSilentHostFixture(t *testing.T) *guidanceFixture {
	t.Helper()
	f := newGuidanceFixture(t)
	f.steps.hosts = newSilentHosts()
	f.steps.readBound = silentHostBound
	return f
}

// TestWardenGuidance_SilentHostLeftOut checks that a warden step whose start lists a repository on an answering host
// and one on a silent host starts when the bound passes. Its prompt ends with the answering repository's entry alone,
// and a warning that names the silent host is logged.
func TestWardenGuidance_SilentHostLeftOut(t *testing.T) {
	t.Parallel()
	f := newSilentHostFixture(t)
	repoA := guidanceRepo(t, map[string]string{guidancePath: "Ship small.\n"}, true)
	repoSilent := guidanceRepo(t, map[string]string{guidancePath: "Test first.\n"}, true)
	running := []grants.BoardRun{{
		Grant: "g1", Epic: "epic-a", Ref: "cap-1", Repository: repoA, RepositoryHost: "box",
		Kind: grants.KindCapture,
	}}
	waiting := []grants.BoardWait{{
		Request: "req-1", Epic: "epic-a", Ref: "cap-2", Repository: repoSilent, RepositoryHost: silentHostName,
		Kind: grants.KindCapture,
	}}
	w := newWardenGuidanceTest(t, f, repoA, running, waiting)

	got := wardenGuidancePrompt(t, f, w)
	if want := guidanceSection(guidanceEntry(repoA, "Ship small.\n")); !strings.HasSuffix(got, want) {
		t.Errorf("warden prompt does not end with the answering repository's section alone:\n%s\nwant suffix:\n%s",
			got, want)
	}
	if logs := f.logs.String(); !strings.Contains(logs, "host="+silentHostName) {
		t.Errorf("log does not name the silent host %q:\n%s", silentHostName, logs)
	}
}

// TestWardenGuidance_FleetSilentHostLeftOut checks that a fleet warden step whose first waiting requests name a
// repository on an answering host and one on a silent host starts when the bound passes. Its prompt ends with the
// answering repository's entry alone.
func TestWardenGuidance_FleetSilentHostLeftOut(t *testing.T) {
	t.Parallel()
	f := newSilentHostFixture(t)
	repoA := guidanceRepo(t, map[string]string{guidancePath: "Ship small.\n"}, true)
	repoSilent := guidanceRepo(t, map[string]string{guidancePath: "Test first.\n"}, true)
	first := []grants.BoardWait{
		{
			Request: "req-1", Ref: "gate-1", Repository: repoA, RepositoryHost: "box",
			Kind: grants.KindCapture,
		},
		{
			Request: "req-2", Ref: "gate-2", Repository: repoSilent, RepositoryHost: silentHostName,
			Kind: grants.KindCapture,
		},
	}

	got := fleetGuidancePrompt(t, f, repoA, first)
	if want := guidanceSection(guidanceEntry(repoA, "Ship small.\n")); !strings.HasSuffix(got, want) {
		t.Errorf("fleet warden prompt does not end with the answering repository's section alone:\n%s\n"+
			"want suffix:\n%s", got, want)
	}
}

// TestGuidanceWake_SilentHostMatchesNothing checks that a match for a pair on a silent host returns false once the
// bound passes, and that a later match tries the host again rather than remembering the failure.
func TestGuidanceWake_SilentHostMatchesNothing(t *testing.T) {
	t.Parallel()
	hosts := newSilentHosts()
	m := NewGuidanceMatcher(hosts, nil)
	m.bound = silentHostBound
	match := m.Match(t.Context(), silentHostName, "/repo/.git")

	if match(silentHostName, "/repo") {
		t.Fatal("Match of a pair on a silent host = true, want false")
	}
	if got := hosts.silent.calls.Load(); got != 1 {
		t.Fatalf("Git calls on the silent host after one Match = %d, want 1", got)
	}
	if match(silentHostName, "/repo") {
		t.Fatal("second Match of a pair on a silent host = true, want false")
	}
	if got := hosts.silent.calls.Load(); got != 2 {
		t.Errorf("Git calls on the silent host after two Matches = %d, want 2: "+
			"the failed resolution was remembered", got)
	}
}
