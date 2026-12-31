package fleetctl

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"

	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	public "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
)

// wireFingerprints pins, for each FleetProtocolVersion, the fingerprint of the wire that version speaks: the descriptor of
// the fleet proto, the imported types its fields carry and the Work id form the Keeper gives. A change that breaks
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
		8: "3582c96d171ea460c75fcc11e925597a1511b30cecd3d2cd733bc4b5e2c84473",
		9: "f12ae266f05c7fb691045d6769d0c471120784ba70405ad277e4ea6e01a9fb82",
	}
}

func TestGuardedPaneWire(t *testing.T) {
	t.Parallel()
	for _, work := range []*fleetv1.Work{
		{Kind: &fleetv1.Work_SendText{SendText: &public.SendTextRequest{Pane: "%2", ExpectedSession: "a"}}},
		{Kind: &fleetv1.Work_SendKeys{SendKeys: &public.SendKeysRequest{Pane: "%2", ExpectedSession: "a"}}},
		{Kind: &fleetv1.Work_MarkSeen{MarkSeen: &public.MarkSeenRequest{Pane: "%2", ExpectedSession: "a"}}},
		{Kind: &fleetv1.Work_PullQueued{PullQueued: &public.PullQueuedRequest{Pane: "%2", ExpectedSession: "a"}}},
	} {
		_, body, err := encodeWork(work)
		if err != nil {
			t.Fatal(err)
		}
		err = sendItem("node", store.InboxItem{ID: 1, Work: body}, func(response *fleetv1.TakeResponse) error {
			got := response.Work
			if got.GuardedPane != "%2" || got.GetSendText().GetPane() != "" || got.GetSendKeys().GetPane() != "" ||
				got.GetMarkSeen().GetPane() != "" || got.GetPullQueued().GetPane() != "" {
				t.Errorf("older host could act on guarded request: %v", got)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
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

// fleetWire keeps fleet.proto first and adds imported definitions in field traversal order.
// Including entire imports would tie the protocol to unrelated delivery messages.
func fleetWire() *descriptorpb.FileDescriptorSet {
	fleet := fleetv1.File_vada_fleet_v1_fleet_proto
	files := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{protodesc.ToFileDescriptorProto(fleet)},
	}
	imports := make(map[string]*descriptorpb.FileDescriptorProto)
	seen := make(map[protoreflect.FullName]bool)
	var visit func(protoreflect.Descriptor)
	visit = func(d protoreflect.Descriptor) {
		if d == nil || seen[d.FullName()] {
			return
		}
		seen[d.FullName()] = true
		file := d.ParentFile()
		if parent, nested := d.Parent().(protoreflect.MessageDescriptor); nested {
			visit(parent)
		}
		// A message descriptor already includes its nested declarations.
		if file != fleet && d.Parent() == file {
			fd := imports[file.Path()]
			if fd == nil {
				fd = &descriptorpb.FileDescriptorProto{
					Name:    proto.String(file.Path()),
					Package: proto.String(string(file.Package())),
					Syntax:  proto.String(file.Syntax().String()),
				}
				imports[file.Path()] = fd
				files.File = append(files.File, fd)
			}
			switch typ := d.(type) {
			case protoreflect.MessageDescriptor:
				fd.MessageType = append(fd.MessageType, protodesc.ToDescriptorProto(typ))
			case protoreflect.EnumDescriptor:
				fd.EnumType = append(fd.EnumType, protodesc.ToEnumDescriptorProto(typ))
			}
		}
		if msg, ok := d.(protoreflect.MessageDescriptor); ok {
			for i := range msg.Fields().Len() {
				field := msg.Fields().Get(i)
				visit(field.Message())
				visit(field.Enum())
			}
		}
	}
	for i := range fleet.Messages().Len() {
		visit(fleet.Messages().Get(i))
	}
	return files
}

// wireFingerprint returns the fingerprint of a wire: the sha256, in hex, of the deterministic marshal of fd followed by the
// Work id form. The id form is the id that idForm gives for each of the numbers 1, 10 and 255.
func wireFingerprint(fd *descriptorpb.FileDescriptorSet, idForm func(int64) (string, error)) (string, error) {
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(fd)
	if err != nil {
		return "", fmt.Errorf("marshal fleet wire descriptors: %w", err)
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
func checkWire(version uint32, fd *descriptorpb.FileDescriptorSet, idForm func(int64) (string, error)) error {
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
		fd := fleetWire()
		if err := checkWire(protocol.FleetProtocolVersion, fd, inboxIDForm); err != nil {
			t.Fatal(err)
		}
	})

	// reportsChange checks that the wire of changed fingerprints differently from the current wire, and that the check
	// against the current version reports the changed fingerprint.
	reportsChange := func(t *testing.T, changed *descriptorpb.FileDescriptorSet, idForm func(int64) (string, error)) {
		t.Helper()
		currentFD := fleetWire()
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
		changed := fleetWire()
		msg := changed.File[0].GetMessageType()[0]
		msg.Field = append(msg.Field, &descriptorpb.FieldDescriptorProto{
			Name:     proto.String("probe"),
			Number:   proto.Int32(probeFieldNumber),
			Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
			JsonName: proto.String("probe"),
		})
		reportsChange(t, changed, inboxIDForm)
	})

	t.Run("schedule_flag_swap_needs_new_version", func(t *testing.T) {
		changed := fleetWire()
		for _, file := range changed.File {
			for _, msg := range file.MessageType {
				if file.GetPackage() != "vada.engine.v1" || msg.GetName() != "Schedule" {
					continue
				}
				fields := make(map[string]*descriptorpb.FieldDescriptorProto)
				for _, field := range msg.Field {
					fields[field.GetName()] = field
				}
				selected, base := fields["selected"], fields["include_base"]
				if selected == nil || base == nil {
					t.Fatal("missing Schedule flags")
				}
				selected.Number, base.Number = base.Number, selected.Number
				reportsChange(t, changed, inboxIDForm)
				return
			}
		}
		t.Fatal("fleet wire omits Schedule")
	})

	t.Run("id_form_change_needs_new_version", func(t *testing.T) {
		changed := fleetWire()
		prefixed := func(seq int64) (string, error) { return "x" + strconv.FormatInt(seq, 10), nil }
		reportsChange(t, changed, prefixed)
	})
}

// Legacy controllers and nodes can discard unknown fields at either hop.
// Neither a pane action nor a seen report may expose the address to them.
func TestLivePaneSeenWire(t *testing.T) {
	t.Parallel()
	read := &public.LivePaneRead{Pane: "%3", ClaudeSession: "first", Changed: 10}
	request := &public.MarkSeenRequest{Host: "host", Live: read}
	work := &fleetv1.Work{Kind: &fleetv1.Work_MarkSeen{MarkSeen: request}}
	_, body, err := encodeWork(work)
	if err != nil {
		t.Fatal(err)
	}
	err = sendItem("node", store.InboxItem{ID: 1, Work: body}, func(response *fleetv1.TakeResponse) error {
		got := response.Work
		if got.GuardedPane != "" || !proto.Equal(got.GetMarkSeen(), request) {
			t.Errorf("live work changed: %v", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, msg := range []proto.Message{request, &fleetv1.ReportSeenRequest{Live: read}} {
		wire, err := proto.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := protodesc.ToDescriptorProto(msg.ProtoReflect().Descriptor())
		descriptor.Field = slices.DeleteFunc(
			descriptor.Field,
			func(f *descriptorpb.FieldDescriptorProto) bool { return f.GetName() == "live" },
		)
		fd, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
			Name: proto.String("legacy.proto"), Syntax: proto.String("proto3"),
			MessageType: []*descriptorpb.DescriptorProto{descriptor},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		legacy := dynamicpb.NewMessage(fd.Messages().Get(0))
		if err = (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(wire, legacy); err != nil {
			t.Fatal(err)
		}
		if legacy.Get(legacy.Descriptor().Fields().ByName("pane")).String() != "" {
			t.Fatalf("legacy address exposed: %v", legacy)
		}
	}
}
