package integration_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	loopback "github.com/joshsymonds/orrery/internal/integration/testdata"
)

// TestLoopbackIdentity gives the disposable relay a private proc tree. Two clients can use the same local port
// to reach different listeners, and a previous connection can still appear before either of them.
func TestLoopbackIdentity(t *testing.T) {
	t.Parallel()
	proc := t.TempDir()
	if err := os.Mkdir(filepath.Join(proc, "net"), 0o700); err != nil {
		t.Fatal(err)
	}
	owner := func(pid, inode, env string) {
		t.Helper()
		dir := filepath.Join(proc, pid)
		if err := os.MkdirAll(filepath.Join(dir, "fd"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("socket:["+inode+"]", filepath.Join(dir, "fd", "3")); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "environ"), env, 0o600)
	}
	owner("101", "11111", "X=1\x00ORRERY_TEST_HOST=example-peer\x00")
	owner("102", "22222", "X=1\x00")
	owner("103", "33333", "X=1\x00")
	owner("104", "33333", "ORRERY_TEST_HOST=example-other\x00")

	who := &loopback.LoopbackIdentity{Proc: proc}
	// ownLogin precedes admission and needs no connected socket.
	login, err := who.WhoIs(t.Context(), "127.1.2.3:37281")
	if err != nil || login == nil || login.Node == nil || login.UserProfile == nil ||
		login.UserProfile.LoginName == "" {
		t.Fatalf("relay login = %v, %v", login, err)
	}
	const (
		live  = "1: 0100007F:ABCD 0302017F:91A1 01 00000000:00000000 00:00000000 00000000 1000 0 11111\n"
		old   = "0: 0100007F:ABCD 0302017F:91A2 06 00000000:00000000 03:000000FF 00000000 0 0 0\n"
		other = "2: 0100007F:ABCD 0402017F:91A1 01 00000000:00000000 00:00000000 00000000 1000 0 22222\n"
		named = "example-peer"
	)
	unnamed := strings.Replace(live, "11111", "22222", 1)
	zero := strings.Replace(live, "11111", "0", 1)
	for _, tc := range []struct{ label, rows, want string }{
		{"live", live, named},
		{"stale first", old + live, named},
		{"stale last", live + old, named},
		{"other listener first", other + live, named},
		{"other listener last", live + other, named},
		{"unnamed", unnamed, "fixture-node"},
		{"different listener address", other, ""},
		{"different listener port", strings.Replace(live, "91A1", "91A2", 1), ""},
		{"different client address", strings.Replace(live, "0100007F", "0200007F", 1), ""},
		{"different client port", strings.Replace(live, "ABCD", "ABCE", 1), ""},
		{"closing", strings.Replace(live, " 01 ", " 08 ", 1), ""},
		{"zero inode first", zero + live, named},
		{"ambiguous socket", live + unnamed, ""},
		{"ambiguous owner", strings.Replace(live, "11111", "33333", 1), ""},
		{"no owner", strings.Replace(live, "11111", "44444", 1), ""},
		{"missing", "", ""},
	} {
		writeFile(t, filepath.Join(proc, "net", "tcp"), tc.rows, 0o600)
		got, err := who.WhoIs(t.Context(), "127.0.0.1:43981")
		if tc.want == "" {
			if err == nil || got != nil {
				t.Errorf("%s: unresolved peer admitted as %v", tc.label, got)
			}
		} else if err != nil || got == nil || got.Node == nil || got.Node.ComputedName != tc.want {
			t.Errorf("%s: got %v, %v, want %q", tc.label, got, err, tc.want)
		}
	}
}
