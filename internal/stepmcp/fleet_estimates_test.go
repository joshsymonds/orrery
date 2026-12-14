package stepmcp

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR4_EvidenceCapture(t *testing.T) {
	const base = `{"commit":"` + captureCommit + `","argv":["/bin/tool"],"briefs":["b"]`
	for _, tc := range []struct {
		name, fields string
		want         *fleetv1.FleetDimensions
	}{
		{"cold", `,"cores":1.25,"memory":750`, &fleetv1.FleetDimensions{CpuCores: proto.Float64(1.25), RamBytes: proto.Int64(750)}},
		{"over", `,"memory":1200`, &fleetv1.FleetDimensions{RamBytes: proto.Int64(1200)}},
		{"under", `,"memory":500`, &fleetv1.FleetDimensions{RamBytes: proto.Int64(500)}},
		{"omitted", "", nil},
		{"zero", `,"memory":0,"cores":0`, &fleetv1.FleetDimensions{RamBytes: proto.Int64(0), CpuCores: proto.Float64(0)}},
		{"partial", `,"gpus":1,"vram":500`, &fleetv1.FleetDimensions{GpuCount: proto.Int64(1), VramBytes: proto.Int64(500)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newCaptureFake()
			if tc.name != "cold" {
				fake.captureReply.RequestId = "capture:7"
				fake.captureReply.Prior = []*fleetv1.FleetFeedback{
					{
						Submitted:   &fleetv1.FleetDimensions{RamBytes: proto.Int64(1200)},
						Actual:      &fleetv1.FleetDimensions{RamBytes: proto.Int64(800)},
						SignedError: &fleetv1.FleetDimensions{RamBytes: proto.Int64(-400)},
					},
				}
			}
			peer := newPeerWithEvidence(t, nil, nil, fake)
			result := peer.tool("evidence_capture", base+tc.fields+"}")
			sent, _ := fake.received()
			if result.isError || len(sent) != 1 || !proto.Equal(sent[0].Estimate, tc.want) {
				t.Fatalf("sent %v: %s", sent, result.text)
			}
			answer := decodeObject(t, result.text)
			if answer["capture"] != "capture-7" || answer["next"] != CaptureNext ||
				(tc.name != "cold" && (answer["requestId"] != "capture:7" || !strings.Contains(result.text, "-400"))) {
				t.Fatal(result.text)
			}
			t.Logf("submitted %v; prior %v; capture ID and end event preserved", tc.want, answer["prior"])
		})
	}
	fake := newCaptureFake()
	peer := newPeerWithEvidence(t, nil, nil, fake)
	for _, bad := range []string{`"cores":1e200`, `"memory":-1`, `"vram":9223372036854775808`, `"gpus":1.5`, `"cores":-1`, `"cores":1,"cores":0`} {
		if got := peer.tool("evidence_capture", base+","+bad+"}"); !got.isError {
			t.Fatalf("accepted %s", bad)
		}
	}
	if sent, _ := fake.received(); len(sent) != 0 {
		t.Fatal("bad hints reached server")
	}
	t.Log("negative, duplicate, fractional devices and overflow refused")
}
