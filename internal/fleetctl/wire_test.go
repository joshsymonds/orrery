package fleetctl

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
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
		6: "093b3dc6a6b432d50e279d43dfb2f2891701050be2c7434ea09f8a5274d0666b",
		7: "29527c62eb2e1ca871f6f175cbf80de969b7d419ef89b09bf520da2d1f266c7f",
		8: "98384c44eec50839c607383cc92c6cbbf0813a0e8c5f9d350648eadc07b1efc1",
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
