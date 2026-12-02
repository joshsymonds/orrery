package fleettest

import (
	"encoding/hex"
	"errors"
	"io/fs"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

func TestFleetGitRunsOnEachAgent(t *testing.T) {
	f := Start(t, "a", "b")
	repo := filepath.Join(f.Roots["b"], "repo")
	if err := f.Hosts["b"].MkdirAll(t.Context(), repo, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Hosts["b"].Git(t.Context(), hostexec.GitCall{Dir: repo, Args: []string{"init", "-q"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		t.Errorf("git init through b made no repository under b's root: %v", err)
	}
	entries, err := os.ReadDir(f.Roots["a"])
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("git init through b left %d entries under a's root, want none", len(entries))
	}
}

func TestFleetReachFollowsStoppedAgent(t *testing.T) {
	f := Start(t, "a")
	if _, err := f.Holders["a"].Sessions(t.Context()); err != nil {
		t.Fatalf("agent a does not answer a call before it stops: %v", err)
	}
	if reach, _ := f.Keeper.Reach("a"); !reach {
		t.Fatal("agent a reads unreachable while it answers")
	}
	f.StopAgent(t, "a")
	addr := f.agents["a"].relay.Addr().String()
	if conn, err := net.Dial("tcp", addr); err == nil {
		_ = conn.Close()
		t.Fatalf("the relay of agent a still accepts connections at %s after it stops", addr)
	}
	f.WaitReach(t, "a", false)
}

func TestFleetOriginTakesCommits(t *testing.T) {
	f := Start(t)
	id := f.PushCommit(t, "second commit")
	if main := runGit(t, f.Origin, "rev-parse", "refs/heads/main"); main != id {
		t.Errorf("main of Origin is %s, want the commit PushCommit returned, %s", main, id)
	}
	if subject := runGit(t, f.Origin, "log", "-1", "--format=%s", id); subject != "second commit" {
		t.Errorf("the commit %s of Origin has subject %q, want %q", id, subject, "second commit")
	}
}

func TestFleetAgentsServeNoListener(t *testing.T) {
	names := []string{"a", "b"}
	f := Start(t, names...)
	// Each agent holds two listeners: its relay, and the listener at its advertised address, which counts each dial and
	// serves none. Nothing else of the fleet listens.
	listeners := make(map[string]bool, 2*len(names))
	for _, name := range names {
		listeners[f.agents[name].relay.Addr().String()] = true
		listeners[f.AdvertisedAddress(t, name)] = true
	}
	if got := listeningSockets(t); !maps.Equal(got, listeners) {
		t.Errorf("listening sockets of this process are %v, want only the relays and the advertised addresses %v",
			slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(listeners)))
	}
	for _, name := range names {
		repo := filepath.Join(f.Roots[name], "repo")
		if err := f.Hosts[name].MkdirAll(t.Context(), repo, 0o750); err != nil {
			t.Fatalf("make the repository of agent %s: %v", name, err)
		}
		gitInit := hostexec.GitCall{Dir: repo, Args: []string{"init", "-q"}}
		if _, err := f.Hosts[name].Git(t.Context(), gitInit); err != nil {
			t.Fatalf("git init through agent %s: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
			t.Errorf("git init through agent %s made no repository under its root: %v", name, err)
		}
		note := filepath.Join(f.Roots[name], "note")
		want := "held on " + name
		if err := os.WriteFile(note, []byte(want), 0o600); err != nil {
			t.Fatal(err)
		}
		data, err := f.Hosts[name].ReadFile(t.Context(), note)
		if err != nil {
			t.Fatalf("read a file through agent %s: %v", name, err)
		}
		if string(data) != want {
			t.Errorf("file read through agent %s = %q, want %q", name, data, want)
		}
	}
}

// listeningSockets returns the address of each TCP socket this process holds in the listening state, as "ip:port".
func listeningSockets(tb testing.TB) map[string]bool {
	tb.Helper()
	owned := make(map[uint64]bool)
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		tb.Fatalf("read the open descriptors: %v", err)
	}
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", fd.Name()))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			tb.Fatalf("read descriptor %s: %v", fd.Name(), err)
		}
		if inode, ok := strings.CutPrefix(target, "socket:["); ok {
			n, parseErr := strconv.ParseUint(strings.TrimSuffix(inode, "]"), 10, 64)
			if parseErr != nil {
				tb.Fatalf("parse socket inode %q: %v", target, parseErr)
			}
			owned[n] = true
		}
	}
	listening := make(map[string]bool)
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, err := os.ReadFile(table)
		if err != nil {
			tb.Fatalf("read %s: %v", table, err)
		}
		for _, line := range strings.Split(string(data), "\n")[1:] {
			fields := strings.Fields(line)
			if len(fields) < 10 || fields[3] != "0A" {
				continue
			}
			inode, err := strconv.ParseUint(fields[9], 10, 64)
			if err != nil {
				tb.Fatalf("parse the inode in %s: %v", table, err)
			}
			if !owned[inode] {
				continue
			}
			addr, err := procAddr(fields[1])
			if err != nil {
				tb.Fatalf("parse the address in %s: %v", table, err)
			}
			listening[addr] = true
		}
	}
	return listening
}

// procAddr returns the "ip:port" that a local address field of /proc/net/tcp names. The address is hex, and each 32-bit
// word of it is in host byte order.
func procAddr(field string) (string, error) {
	host, port, ok := strings.Cut(field, ":")
	if !ok {
		return "", errors.New("address " + field + " has no port")
	}
	raw, err := hex.DecodeString(host)
	if err != nil {
		return "", err
	}
	for i := 0; i+4 <= len(raw); i += 4 {
		slices.Reverse(raw[i : i+4])
	}
	ip, ok := netip.AddrFromSlice(raw)
	if !ok {
		return "", errors.New("address " + field + " has no IP")
	}
	p, err := strconv.ParseUint(port, 16, 16)
	if err != nil {
		return "", err
	}
	return netip.AddrPortFrom(ip.Unmap(), uint16(p)).String(), nil
}
