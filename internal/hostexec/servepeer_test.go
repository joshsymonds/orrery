package hostexec

import (
	"net"
	"strings"
	"testing"
)

func TestDeliveryPeerRejectsNonUnixTransport(t *testing.T) {
	t.Parallel()
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	if PublicServePeer(server) {
		t.Fatal("a non-Unix transport was identified as the controller's public server")
	}
}

func TestDeliveryPeerRequiresServeSubcommand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args string
		want bool
	}{
		{"orrery serve --allow-login example", true},
		{"orrery -L test --socket /a serve --listen localhost", true},
		{"orrery -S=/a --socket=/b serve", true},
		{"orrery -- serve", true},
		{"orrery plan decide serve", false},
		{"orrery --socket serve", false},
		{"orrery -L serve plan decide", false},
		{"orrery --invalid serve", false},
		{"serve", false},
	} {
		if got := isPublicCommand(strings.Fields(tc.args)); got != tc.want {
			t.Errorf("%q: serve = %v, want %v", tc.args, got, tc.want)
		}
	}
}
