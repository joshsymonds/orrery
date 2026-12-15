package fleetctl

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// wireFingerprints pins, for each FleetProtocolVersion, the fingerprint of the wire that version speaks: the descriptor of
// the fleet proto and the Work id form the Keeper gives. A change to either changes the fingerprint. A change that breaks
// the wire raises FleetProtocolVersion and adds its row here; an additive change keeps FleetProtocolVersion, and the row
// of the current version is re-pinned to the new fingerprint.
func wireFingerprints() map[uint32]string {
	return map[uint32]string{
		2: "f546851bc9be977b8e3b70f0336d67e809512778ac0b563d627395cf06961f80",
		3: "93759ed3ec57d8c5746d153a4a3f1d9b40ae07f1d9eff953caa59dbab393bf4b",
		4: "da93dd401102b8e187cf5bd4e5866ee71d6d95bbb490efe94fef77d5010a8864",
		5: "111245a3f5255eaf520bfadd329cb5ab7ee8e413b28862b616bca5fbf8d7e638",
		6: "0619d3af4a30f1dfdcaa472795fcfa132a444ebc3c2582d15846150c95f1ddbf",
		7: "ad20fa8422c6adb51997cc499d6848564df82368c70f1a6a78b81cf5b747d05e",
	}
}

// inboxIDForm returns the Work id the Keeper gives the inbox item numbered seq, which is its decimal id. It reads the id from
// workOf, the Keeper's own decoding of an item, so that the id form is read from the ids the Keeper gives, not from a copy.
func inboxIDForm(seq int64) (string, error) {
	work, err := workOf(store.InboxItem{ID: seq})
	if err != nil {
		return "", err
	}
	return work.GetId(), nil
}

// wireFingerprint returns the fingerprint of a wire: the sha256, in hex, of the deterministic marshal of fd followed by the
// Work id form. The id form is the id that idForm gives for each of the numbers 1, 10 and 255.
func wireFingerprint(fd *descriptorpb.FileDescriptorProto, idForm func(int64) (string, error)) (string, error) {
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(fd)
	if err != nil {
		return "", fmt.Errorf("marshal the fleet proto descriptor: %w", err)
	}
	ids := "inbox:decimal"
	for _, seq := range []int64{1, 10, 255} {
		id, idErr := idForm(seq)
		if idErr != nil {
			return "", idErr
		}
		ids += " " + id
	}
	sum := sha256.Sum256(append(raw, ids...))
	return hex.EncodeToString(sum[:]), nil
}

// checkWire reports why a wire does not match the fingerprint pinned for version: it names the fingerprint of the wire and
// the pinned one, or that no row is pinned. It returns nil when the wire matches.
func checkWire(version uint32, fd *descriptorpb.FileDescriptorProto, idForm func(int64) (string, error)) error {
	got, err := wireFingerprint(fd, idForm)
	if err != nil {
		return err
	}
	want, pinned := wireFingerprints()[version]
	if pinned && got == want {
		return nil
	}
	const advice = "raise FleetProtocolVersion and add a row for the new version to wireFingerprints"
	if !pinned {
		return fmt.Errorf("the fleet wire fingerprints to %s, and wireFingerprints has no row for "+
			"FleetProtocolVersion %d: %s", got, version, advice)
	}
	return fmt.Errorf("the fleet wire fingerprints to %s, but wireFingerprints pins %s for "+
		"FleetProtocolVersion %d: %s", got, want, version, advice)
}

// probeFieldNumber is the highest field number a message can take, which no message of the fleet proto uses.
const probeFieldNumber = 536870911

// TestFleetProtocolCoversWire fails when the fleet wire changes without FleetProtocolVersion changing: when a fleet proto
// message changes, or the Work id form does.
func TestFleetProtocolCoversWire(t *testing.T) {
	t.Run("current_wire_matches_version", func(t *testing.T) {
		fd := protodesc.ToFileDescriptorProto(fleetv1.File_orrery_fleet_v1_fleet_proto)
		if err := checkWire(protocol.FleetProtocolVersion, fd, inboxIDForm); err != nil {
			t.Fatal(err)
		}
	})

	// reportsChange checks that the wire of changed fingerprints differently from the current wire, and that the check
	// against the current version reports the changed fingerprint.
	reportsChange := func(t *testing.T, changed *descriptorpb.FileDescriptorProto, idForm func(int64) (string, error)) {
		t.Helper()
		currentFD := protodesc.ToFileDescriptorProto(fleetv1.File_orrery_fleet_v1_fleet_proto)
		current, err := wireFingerprint(currentFD, inboxIDForm)
		if err != nil {
			t.Fatal(err)
		}
		got, err := wireFingerprint(changed, idForm)
		if err != nil {
			t.Fatal(err)
		}
		if got == current {
			t.Fatalf("the changed wire fingerprints to %s, the same as the current wire", got)
		}
		err = checkWire(protocol.FleetProtocolVersion, changed, idForm)
		if err == nil {
			t.Fatalf("the check passed the changed wire, which fingerprints to %s", got)
		}
		if !strings.Contains(err.Error(), got) {
			t.Fatalf("the check reported %q, which does not name the changed fingerprint %s", err, got)
		}
	}

	t.Run("proto_change_needs_new_version", func(t *testing.T) {
		changed := protodesc.ToFileDescriptorProto(fleetv1.File_orrery_fleet_v1_fleet_proto)
		msg := changed.GetMessageType()[0]
		msg.Field = append(msg.Field, &descriptorpb.FieldDescriptorProto{
			Name:     proto.String("probe"),
			Number:   proto.Int32(probeFieldNumber),
			Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
			JsonName: proto.String("probe"),
		})
		reportsChange(t, changed, inboxIDForm)
	})

	t.Run("id_form_change_needs_new_version", func(t *testing.T) {
		changed := protodesc.ToFileDescriptorProto(fleetv1.File_orrery_fleet_v1_fleet_proto)
		prefixed := func(seq int64) (string, error) { return "x" + strconv.FormatInt(seq, 10), nil }
		reportsChange(t, changed, prefixed)
	})
}

// fieldOf returns the field of the generated fleet proto's message named message that is named field, and fails the test
// when the message or the field is missing.
func fieldOf(t *testing.T, message, field string) protoreflect.FieldDescriptor {
	t.Helper()
	msg := fleetv1.File_orrery_fleet_v1_fleet_proto.Messages().ByName(protoreflect.Name(message))
	if msg == nil {
		t.Fatalf("the fleet proto has no message %s", message)
	}
	fd := msg.Fields().ByName(protoreflect.Name(field))
	if fd == nil {
		t.Fatalf("the fleet proto's %s has no field %s", message, field)
	}
	return fd
}

// TestFleetR9_CombinedWire checks the joined fleet wire: FleetReadings.process_scope_id is field 15 and a string, and
// FileSpec.max_bytes is field 10 and a uint32. Both round trip through protobuf with nonzero values, and the wire they
// make verifies against the fingerprint of FleetProtocolVersion, which it logs.
func TestFleetR9_CombinedWire(t *testing.T) {
	t.Parallel()
	scope := fieldOf(t, "FleetReadings", "process_scope_id")
	if scope.Number() != 15 || scope.Kind() != protoreflect.StringKind {
		t.Fatalf("process_scope_id is field %d of kind %v, want field 15 of kind string", scope.Number(), scope.Kind())
	}
	limit := fieldOf(t, "FileSpec", "max_bytes")
	if limit.Number() != 10 || limit.Kind() != protoreflect.Uint32Kind {
		t.Fatalf("max_bytes is field %d of kind %v, want field 10 of kind uint32", limit.Number(), limit.Kind())
	}

	readings := &fleetv1.FleetReadings{ProcessScopeId: "scope-r9"}
	raw, err := proto.Marshal(readings)
	if err != nil {
		t.Fatal(err)
	}
	wantTag := protowire.AppendTag(nil, 15, protowire.BytesType)
	if !bytes.HasPrefix(raw, wantTag) {
		t.Fatalf("process_scope_id encodes as % x, want the tag % x of field 15", raw, wantTag)
	}
	var gotReadings fleetv1.FleetReadings
	if err = proto.Unmarshal(raw, &gotReadings); err != nil {
		t.Fatal(err)
	}
	if gotReadings.GetProcessScopeId() != "scope-r9" {
		t.Fatalf("process_scope_id round trips as %q, want %q", gotReadings.GetProcessScopeId(), "scope-r9")
	}

	spec := &fleetv1.FileSpec{Operation: fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED, MaxBytes: 4096}
	raw, err = proto.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	wantSpec := protowire.AppendVarint(protowire.AppendTag(nil, 10, protowire.VarintType), 4096)
	if !bytes.Contains(raw, wantSpec) {
		t.Fatalf("max_bytes encodes in % x, want % x of field 10", raw, wantSpec)
	}
	var gotSpec fleetv1.FileSpec
	if err = proto.Unmarshal(raw, &gotSpec); err != nil {
		t.Fatal(err)
	}
	if gotSpec.GetMaxBytes() != 4096 || gotSpec.GetOperation() != spec.GetOperation() {
		t.Fatalf("FileSpec round trips as %v, want max_bytes 4096 and operation %v", &gotSpec, spec.GetOperation())
	}

	fd := protodesc.ToFileDescriptorProto(fleetv1.File_orrery_fleet_v1_fleet_proto)
	if err = checkWire(protocol.FleetProtocolVersion, fd, inboxIDForm); err != nil {
		t.Fatalf("the combined wire does not verify: %v", err)
	}
	fingerprint, err := wireFingerprint(fd, inboxIDForm)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("combined fleet wire verified at FleetProtocolVersion %d, fingerprint %s", protocol.FleetProtocolVersion,
		fingerprint)
}
