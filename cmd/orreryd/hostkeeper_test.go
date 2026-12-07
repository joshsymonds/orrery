package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/notice"
)

// TestUpdateOrreryKeeperReadsHostsToml checks that the keeper newHostKeeper builds answers the controller's own name, as
// one of its hosts, and each remote host that the hosts file under XDG_CONFIG_HOME lists, before that host has reported
// anything, with heard 0.
func TestUpdateOrreryKeeperReadsHostsToml(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	config := t.TempDir()
	dir := filepath.Join(config, "orrery")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("make hosts directory: %v", err)
	}
	const hostsFile = "[[hosts]]\nname = \"synthetic-remote\"\naddress = \"synthetic-remote.example.net:7443\"\n"
	if err := os.WriteFile(filepath.Join(dir, "hosts.toml"), []byte(hostsFile), 0o600); err != nil {
		t.Fatalf("write hosts file: %v", err)
	}
	getenv := func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return config
		}
		return ""
	}

	sinks := newPaneSinks(noticeHostStart, true)
	sender := &recordSender{}
	notices := notice.New(noticeHostController, sender, sinks.Now, slog.New(slog.DiscardHandler))
	hub := newNoticeHostRelay(t, sinks, notices)
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	keeper, err := newHostKeeper(ctx, st, hub, sinks.Now, slog.New(slog.DiscardHandler), getenv)
	if err != nil {
		t.Fatalf("newHostKeeper: %v", err)
	}

	hosts, err := keeper.Hosts(ctx)
	if err != nil {
		t.Fatalf("Hosts: %v", err)
	}
	want := []*fleetv1.HostRecord{{Name: noticeHostController}, {Name: "synthetic-remote"}}
	if len(hosts) != len(want) {
		t.Fatalf("Hosts = %v, want %v", hosts, want)
	}
	for i := range want {
		if !proto.Equal(hosts[i], want[i]) {
			t.Errorf("Hosts[%d] = %v, want %v: heard 0 before the host has reported", i, hosts[i], want[i])
		}
	}
}
