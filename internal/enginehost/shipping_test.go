package enginehost

import (
	"maps"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestShippingEpicAuthority(t *testing.T) {
	t.Parallel()
	c := steerOnlyWorld(t)
	call := func(who, text, until string, clearIt bool) (string, error) {
		req := connect.NewRequest(
			&v1.ShippingEpicRequest{Id: epicServiceID, Instruction: text, Until: until, Clear: clearIt},
		)
		if who != "" {
			maps.Copy(req.Header(), sessionHeader(who))
		}
		reply, err := c.ShippingEpic(t.Context(), req)
		if err != nil {
			return "", err
		}
		return reply.Msg.GetInstruction(), nil
	}
	if got, err := call(steerOnlySteerer, "next release", "", false); err != nil || got != "next release" {
		t.Fatalf("direct: %q %v", got, err)
	}
	for _, who := range []string{steerOnlyStep, steerOnlyOther, "missing"} {
		if _, err := call(who, "", "", true); err == nil {
			t.Errorf("allowed %s", who)
		}
	}
	if _, err := call("", "rush", "tomorrow", false); err == nil {
		t.Error("accepted invalid expiry")
	}
	if _, err := call("", "rush", "", true); err == nil {
		t.Error("accepted conflicting directions")
	}
	if got, err := call("", "", "", false); err != nil || got != "next release" {
		t.Fatalf("read: %q %v", got, err)
	}
	if got, err := call("", "", "", true); err != nil || got != "" {
		t.Fatalf("clear: %q %v", got, err)
	}
}
