package fleetctl

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// fleetMessages returns every message of the fleet proto, nested messages included, in declaration order.
func fleetMessages() []protoreflect.MessageDescriptor {
	var out []protoreflect.MessageDescriptor
	var walk func(msgs protoreflect.MessageDescriptors)
	walk = func(msgs protoreflect.MessageDescriptors) {
		for i := range msgs.Len() {
			msg := msgs.Get(i)
			out = append(out, msg)
			walk(msg.Messages())
		}
	}
	walk(fleetv1.File_orrery_fleet_v1_fleet_proto.Messages())
	return out
}

// TestFleetIsProtobufNoStringVocabulary shows that no message of the fleet proto has a string field whose name is, or ends
// in, a vocabulary word: a kind, code, operation, reason, state, errno, from or to is an enum in the proto.
func TestFleetIsProtobufNoStringVocabulary(t *testing.T) {
	// words are the vocabulary a string field may not be named by, or end in: each is carried as an enum.
	words := []string{"kind", "code", "op", "operation", "reason", "state", "errno", "from", "to"}
	var violations []string
	for _, msg := range fleetMessages() {
		fields := msg.Fields()
		for i := range fields.Len() {
			field := fields.Get(i)
			if field.Kind() != protoreflect.StringKind {
				continue
			}
			name := string(field.Name())
			for _, word := range words {
				if strings.HasSuffix(name, word) {
					violations = append(violations, string(field.FullName()))
					break
				}
			}
		}
	}
	if len(violations) > 0 {
		t.Errorf("fleet proto string fields that carry a vocabulary word, which an enum must carry: %v", violations)
	}
}

// TestFleetIsProtobufNoEncodedFields shows that the only bytes fields of the fleet proto are the raw payloads the test names,
// so that no field carries JSON or another encoding. Each named payload must be a bytes field, so the list cannot go stale.
func TestFleetIsProtobufNoEncodedFields(t *testing.T) {
	// rawPayloads are the bytes fields that carry raw payloads: the stdin of a git run, the stdout and stderr of a git run and
	// of a command, and the data of a file.
	rawPayloads := []string{
		"orrery.fleet.v1.GitSpec.stdin",
		"orrery.fleet.v1.GitAnswer.stdout",
		"orrery.fleet.v1.GitAnswer.stderr",
		"orrery.fleet.v1.CommandAnswer.stdout",
		"orrery.fleet.v1.CommandAnswer.stderr",
		"orrery.fleet.v1.FileSpec.data",
		"orrery.fleet.v1.FileAnswer.data",
	}
	var bytesFields []string
	for _, msg := range fleetMessages() {
		fields := msg.Fields()
		for i := range fields.Len() {
			field := fields.Get(i)
			if field.Kind() == protoreflect.BytesKind {
				bytesFields = append(bytesFields, string(field.FullName()))
			}
		}
	}
	for _, name := range bytesFields {
		if !slices.Contains(rawPayloads, name) {
			t.Errorf("%s is a bytes field that is not a raw payload, so it would carry an encoding", name)
		}
	}
	for _, name := range rawPayloads {
		if !slices.Contains(bytesFields, name) {
			t.Errorf("%s is named as a raw payload but is no bytes field of the fleet proto", name)
		}
	}
}

// TestFleetIsProtobufStoreKindIsEnum shows that the store's inbox item carries its kind as the fleetv1.WorkKind enum, not as a
// string.
func TestFleetIsProtobufStoreKindIsEnum(t *testing.T) {
	field, ok := reflect.TypeOf(store.InboxItem{}).FieldByName("Kind")
	if !ok {
		t.Fatal("store.InboxItem has no Kind field")
	}
	if want := reflect.TypeFor[fleetv1.WorkKind](); field.Type != want {
		t.Errorf("store.InboxItem.Kind is %v, want %v", field.Type, want)
	}
}

// TestFleetIsProtobufVersionRaised shows that the fleet protocol version is above 2, so a build that speaks the enum wire is
// not mistaken for the version before it, and that the version has a pinned wire fingerprint.
func TestFleetIsProtobufVersionRaised(t *testing.T) {
	if protocol.FleetProtocolVersion <= 2 {
		t.Errorf("FleetProtocolVersion is %d, want above 2", protocol.FleetProtocolVersion)
	}
	if _, pinned := wireFingerprints()[protocol.FleetProtocolVersion]; !pinned {
		t.Errorf("wireFingerprints has no row for FleetProtocolVersion %d", protocol.FleetProtocolVersion)
	}
}
