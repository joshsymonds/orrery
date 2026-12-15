package fleettransport

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

func TestFleetR9_ReviewedWire(t *testing.T) {
	t.Run("deterministic-round-trip", reviewedRoundTrip)
	t.Run("digest-sensitivity", reviewedDigest)
	t.Run("malformed-refused", reviewedMalformed)
	t.Run("legacy-absent", reviewedLegacy)
}

func reviewedExchange() *wire.ReviewedExchange {
	return &wire.ReviewedExchange{
		Version:        ReviewedVersion,
		Source:         &wire.Blob{Sha256: strings.Repeat("d", 64), SizeBytes: 11},
		Request:        &wire.Blob{Sha256: strings.Repeat("e", 64), SizeBytes: 7},
		Outputs:        []*wire.Output{{Path: "out/report.xml", Required: true, Delivery: wire.Delivery_DELIVERY_RETURN}},
		TransferSha256: strings.Repeat("f", 64),
	}
}

func reviewedManifest(exchange *wire.ReviewedExchange) *wire.Manifest {
	return &wire.Manifest{
		Pins:     &fleetv1.FleetPins{Profile: "portable"},
		Argv:     []string{"check"},
		Tree:     ".",
		Reviewed: exchange,
	}
}

func reviewedDigestOf(t *testing.T, manifest *wire.Manifest) string {
	t.Helper()
	digest, err := ManifestSHA256(manifest)
	if err != nil {
		t.Fatalf("digest: %v", err)
	}
	return digest
}

func reviewedRoundTrip(t *testing.T) {
	manifest := reviewedManifest(reviewedExchange())
	first, err := proto.MarshalOptions{Deterministic: true}.Marshal(manifest)
	if err != nil {
		t.Fatal("could not encode manifest")
	}
	var decoded wire.Manifest
	if err := proto.Unmarshal(first, &decoded); err != nil {
		t.Fatal("could not decode manifest")
	}
	second, err := proto.MarshalOptions{Deterministic: true}.Marshal(&decoded)
	if err != nil || !bytes.Equal(first, second) || !proto.Equal(manifest, &decoded) {
		t.Fatal("reviewed exchange is not a deterministic round trip")
	}
	fence := protocolFence()
	fence.ManifestSha256 = reviewedDigestOf(t, manifest)
	frame := &wire.Frame{Version: ProtocolVersion, Fence: fence, Operation: &wire.Frame_Prepare{Prepare: manifest}}
	var stream bytes.Buffer
	if err := WriteFrame(&stream, frame); err != nil {
		t.Fatalf("write frame: %v", err)
	}
	got, err := ReadFrame(&stream)
	if err != nil || !proto.Equal(got, frame) {
		t.Fatalf("frame round trip: %v", err)
	}
	t.Logf("reviewed manifest %d bytes: digest and typed references match", len(first))
}

func reviewedDigest(t *testing.T) {
	base := reviewedDigestOf(t, reviewedManifest(reviewedExchange()))
	changes := map[string]func(*wire.ReviewedExchange){
		"source":   func(e *wire.ReviewedExchange) { e.Source.Sha256 = strings.Repeat("0", 64) },
		"request":  func(e *wire.ReviewedExchange) { e.Request.SizeBytes = 8 },
		"transfer": func(e *wire.ReviewedExchange) { e.TransferSha256 = strings.Repeat("1", 64) },
		"output":   func(e *wire.ReviewedExchange) { e.Outputs[0].Path = "out/other.xml" },
		"version":  func(e *wire.ReviewedExchange) { e.Version = ReviewedVersion + 1 },
	}
	for name, change := range changes {
		exchange := reviewedExchange()
		change(exchange)
		if got, err := ManifestSHA256(reviewedManifest(exchange)); err == nil && got == base {
			t.Fatalf("%s change left the manifest digest unchanged", name)
		}
	}
}

func reviewedMalformed(t *testing.T) {
	malformed := map[string]func(*wire.ReviewedExchange){
		"unknown-version": func(e *wire.ReviewedExchange) { e.Version = ReviewedVersion + 1 },
		"missing-source":  func(e *wire.ReviewedExchange) { e.Source = nil },
		"empty-request":   func(e *wire.ReviewedExchange) { e.Request.SizeBytes = 0 },
		"bad-digest":      func(e *wire.ReviewedExchange) { e.Source.Sha256 = "not-hex" },
		"no-transfer":     func(e *wire.ReviewedExchange) { e.TransferSha256 = "" },
		"no-outputs":      func(e *wire.ReviewedExchange) { e.Outputs = nil },
		"undelivered":     func(e *wire.ReviewedExchange) { e.Outputs[0].Delivery = wire.Delivery_DELIVERY_UNSPECIFIED },
	}
	for name, break_ := range malformed {
		exchange := reviewedExchange()
		break_(exchange)
		manifest := reviewedManifest(exchange)
		if _, err := ManifestSHA256(manifest); !errors.Is(err, ErrReviewed) {
			t.Fatalf("%s: digest accepted incomplete exchange: %v", name, err)
		}
		fence := protocolFence()
		fence.ManifestSha256 = strings.Repeat("a", 64)
		frame := &wire.Frame{Version: ProtocolVersion, Fence: fence, Operation: &wire.Frame_Prepare{Prepare: manifest}}
		if err := WriteFrame(&bytes.Buffer{}, frame); !errors.Is(err, ErrReviewed) {
			t.Fatalf("%s: frame accepted incomplete exchange: %v", name, err)
		}
	}
}

func reviewedLegacy(t *testing.T) {
	manifest := reviewedManifest(nil)
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(manifest)
	if err != nil {
		t.Fatal("could not encode manifest")
	}
	for len(data) > 0 {
		num, typ, n := protowire.ConsumeTag(data)
		if n < 0 {
			t.Fatal("malformed legacy encoding")
		}
		if num == 17 {
			t.Fatal("legacy manifest encodes a reviewed exchange")
		}
		size := protowire.ConsumeFieldValue(num, typ, data[n:])
		if size < 0 {
			t.Fatal("malformed legacy field")
		}
		data = data[n+size:]
	}
	if _, err := ManifestSHA256(manifest); err != nil {
		t.Fatalf("legacy manifest refused: %v", err)
	}
}
