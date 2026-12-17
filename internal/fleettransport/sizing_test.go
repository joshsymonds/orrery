package fleettransport

import (
	"bytes"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// TestFleetR9_SizingSources: a request carries the controller-bound sizing provenance. Its schema-declared
// sizing_sources string map is admitted by descriptor identity; unknown fields, unknown enums and every other map
// stay refused.
func TestFleetR9_SizingSources(t *testing.T) {
	t.Run("supported-with-populated-sizing-sources", sizingSupported)
	t.Run("refused-unknown-or-undeclared", sizingRefused)
	t.Run("canonical-encoding-stable", sizingCanonical)
}

func sizingRequest() *fv.FleetRequest {
	digest := strings.Repeat("a", 64)
	rev := &fv.FleetRevision{Commit: "code", Tree: "tree", Blob: "declaration", Sha256: digest}
	return &fv.FleetRequest{
		RequestId: "request-a",
		Keys: []*fv.FleetWorkKey{
			{Kind: fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND, Repository: "paper", WorkId: "occurrence"},
		},
		Argv: []string{"check"},
		Pins: &fv.FleetPins{
			CodeRevision:       rev,
			Declaration:        rev,
			DeclarationVersion: fleet.Version,
			Source:             fv.FleetSource_FLEET_SOURCE_PROJECT,
			Profile:            "check",
		},
		Submitted: &fv.FleetDimensions{CpuCores: proto.Float64(2), RamBytes: proto.Int64(1 << 30)},
		Provenance: &fv.FleetProvenance{
			Session:     "session-b",
			Role:        "director",
			Project:     "orrery",
			Workload:    "check",
			Environment: "lab",
			Sizing:      &fv.FleetDimensions{CpuCores: proto.Float64(2)},
			SizingSources: map[string]string{
				"cpu_cores": "history",
				"ram_bytes": "minimum",
			},
		},
	}
}

func sizingSupported(t *testing.T) {
	req := sizingRequest()
	if !supportedRequest(req) {
		t.Fatal("request with a populated sizing_sources map was refused")
	}
	absent := proto.CloneOf(req)
	absent.Provenance.SizingSources = nil
	if !supportedRequest(absent) {
		t.Fatal("request without a sizing_sources map was refused")
	}
	if got := req.GetProvenance().GetSizingSources()["ram_bytes"]; got != "minimum" {
		t.Fatalf("sizing_sources lost its provenance: ram_bytes=%q", got)
	}
	t.Log("populated sizing_sources admitted; provenance values preserved")
}

func sizingRefused(t *testing.T) {
	unknown := protowire.AppendBytes(protowire.AppendTag(nil, 99, protowire.BytesType), nil)
	for _, tc := range []struct {
		name  string
		alter func(*fv.FleetRequest)
	}{
		{"unknown-field-request", func(r *fv.FleetRequest) { r.ProtoReflect().SetUnknown(unknown) }},
		{"unknown-field-provenance", func(r *fv.FleetRequest) { r.Provenance.ProtoReflect().SetUnknown(unknown) }},
		{"unknown-enum-work-kind", func(r *fv.FleetRequest) { r.Keys[0].Kind = fv.FleetWorkKind(99) }},
		{"undeclared-map-in-prior-readings", func(r *fv.FleetRequest) {
			r.Prior = []*fv.FleetFeedback{{Readings: &fv.FleetReadings{Scope: &fv.FleetSample{
				Missing: map[string]string{"busy_cores": "first sample"},
			}}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := sizingRequest()
			tc.alter(req)
			if supportedRequest(req) {
				t.Fatal("request with an unknown field, unknown enum or undeclared map was admitted")
			}
		})
	}
}

func sizingCanonical(t *testing.T) {
	req := sizingRequest()
	first, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		t.Fatal("could not encode request")
	}
	var decoded fv.FleetRequest
	if err := proto.Unmarshal(first, &decoded); err != nil {
		t.Fatal("could not decode request")
	}
	second, err := proto.MarshalOptions{Deterministic: true}.Marshal(&decoded)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal("deterministic encoding of a populated sizing_sources map is not stable")
	}
	if !supportedRequest(&decoded) {
		t.Fatal("decoded request with a populated sizing_sources map was refused")
	}
}
