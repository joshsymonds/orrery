package main

import (
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"tailscale.com/tailcfg"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
)

// TestRelayRefusesHostsThroughOrreryd checks that a --sessions orreryd with --relay-listen and a hosts file that lists
// agent b answers a Hosts.QueueUpdate that the relay admits, from agent b with the fleet secret, as unimplemented.
func TestRelayRefusesHostsThroughOrreryd(t *testing.T) {
	getenv, root := hostMigrationEnv(t, relayHostsFile)
	relayAddr := relayFreeAddr(t)
	args := append(hostMigrationSessionArgs(t, filepath.Join(root, "orreryd.sock")),
		"--relay-listen", relayAddr, "--fleet-secret", relaySecretFile(t))
	opts, err := parseFlags(args, getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	opts.relayWhoIs = relayWhoIs{own: relayAddr, peer: &tailcfg.Node{Name: relayAgentFQDN + "."}}
	startHostMigrationServe(t, getenv, opts)

	hosts := fleetv1connect.NewHostsClient(relayHTTP(t, relayAddr), "http://hosts.invalid", secretOption())
	req := connect.NewRequest(&fleetv1.HostsQueueUpdateRequest{
		Host: "a", TargetBuild: "abc123", Argv: []string{"sh", "-c", "true"},
	})
	_, err = hosts.QueueUpdate(t.Context(), req)
	if got := connect.CodeOf(err); got != connect.CodeUnimplemented {
		t.Fatalf("QueueUpdate through the relay at %s = code %v (%v), want %v",
			relayAddr, got, err, connect.CodeUnimplemented)
	}
}
