//go:build linux

package fleetinstall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The literal records below are the canonical encodings the spot custody
// records had before the codec existed. Member names, their order and the
// absence of omitted members are part of the on-disk and wire format.

const (
	literalPremeasureIdentity = `{"Slot":"slot-a","Class":"class-b","Launcher":"launcher","JournalRevision":7,` +
		`"Generation":3,"LaunchOperation":"op-1","Region":"us-east-1","Instance":"i-0abc","Name":"node-1"}`
	literalLaunchPin = `{"Operation":"op-1","Region":"us-east-1","Instance":"i-0abc","Name":"node-1",` +
		`"Key":"orrery-spot ssh-ed25519 AAAA"}`
	literalProvisionalPin = `{"Identity":` + literalPremeasureIdentity + `,"Pin":` + literalLaunchPin + `}`
)

func literalIdentity() PremeasureIdentity {
	return PremeasureIdentity{
		Slot:            "slot-a",
		Class:           "class-b",
		Launcher:        "launcher",
		JournalRevision: 7,
		Generation:      3,
		LaunchOperation: "op-1",
		Region:          "us-east-1",
		Instance:        "i-0abc",
		Name:            "node-1",
	}
}

func literalProvisional() ProvisionalPin {
	return ProvisionalPin{
		Identity: literalIdentity(),
		Pin:      LaunchPin{"op-1", "us-east-1", "i-0abc", "node-1", "orrery-spot ssh-ed25519 AAAA"},
	}
}

func TestSpotRecordsKeepLiteralCanonicalEncoding(t *testing.T) {
	identity, err := literalIdentity().canonicalJSON()
	exportOK(t, err)
	if string(identity) != literalPremeasureIdentity {
		t.Fatalf("identity encoding changed:\n got %s\nwant %s", identity, literalPremeasureIdentity)
	}
	pin, err := literalProvisional().Pin.canonicalJSON()
	exportOK(t, err)
	if string(pin) != literalLaunchPin {
		t.Fatalf("launch pin encoding changed:\n got %s\nwant %s", pin, literalLaunchPin)
	}
	provisional, err := literalProvisional().canonicalJSON()
	exportOK(t, err)
	if string(provisional) != literalProvisionalPin {
		t.Fatalf("provisional encoding changed:\n got %s\nwant %s", provisional, literalProvisionalPin)
	}
}

func TestSpotRecordsDecodeLiteralCanonicalEncoding(t *testing.T) {
	stored, err := decodeProvisional([]byte(literalProvisionalPin))
	exportOK(t, err)
	if stored != literalProvisional() {
		t.Fatalf("decoded provisional pin = %+v, want %+v", stored, literalProvisional())
	}
}

// The serve path decodes its request strictly: a member the identity does not
// name is refused, and the canonical literal is accepted.
func TestPremeasureRequestStrictlyRefusesUnknownMembers(t *testing.T) {
	decode := func(data string) error {
		var id PremeasureIdentity
		return decodeFields([]byte(data), true, premeasureFields(&id))
	}
	if err := decode(literalPremeasureIdentity); err != nil {
		t.Fatalf("literal identity refused: %v", err)
	}
	unknown := strings.TrimSuffix(literalPremeasureIdentity, "}") + `,"Extra":1}`
	if err := decode(unknown); err == nil {
		t.Fatal("identity with an unknown member was accepted")
	}
}

func TestLoadProvisionalAcceptsLiteralOnDiskRecord(t *testing.T) {
	root := t.TempDir()
	exportOK(t, os.Chmod(root, 0700))
	id := literalIdentity()
	name := pinName(provisionalID(id.LaunchOperation))
	exportOK(t, os.WriteFile(filepath.Join(root, name), []byte(literalProvisionalPin), 0600))

	stored, err := LoadProvisional(root, id)
	exportOK(t, err)
	if stored != literalProvisional() {
		t.Fatalf("loaded provisional pin = %+v, want %+v", stored, literalProvisional())
	}

	// Byte comparison is part of the contract: a record with a trailing
	// newline is not the canonical encoding and is refused, never rebuilt.
	exportOK(t, os.WriteFile(filepath.Join(root, name), []byte(literalProvisionalPin+"\n"), 0600))
	if _, err := LoadProvisional(root, id); err == nil {
		t.Fatal("non-canonical provisional record was accepted")
	}
}
