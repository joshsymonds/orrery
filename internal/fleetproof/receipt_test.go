package fleetproof

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Exercise the controller boundary in isolated storage with invented inputs.
func receiptInput(id string) *v1.FleetExercise {
	return &v1.FleetExercise{
		Version: Version, ExerciseId: "exercise-" + id, ReceiptId: id, Provenance: liveProof,
		Scenario: &v1.FleetScenarioRef{Version: Version, ScenarioId: "four"},
	}
}

func receiptStore(t *testing.T) (ReceiptWriter, ReceiptReader) {
	t.Helper()
	state := t.TempDir()
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	return ReceiptWriter{
		StateDir: state,
		AliasKey: sha256.Sum256([]byte("private-key")),
	}, ReceiptReader{
		StateDir: state,
	}
}

func sealInput(t *testing.T, writer ReceiptWriter, input *v1.FleetExercise) Receipt {
	t.Helper()
	sealed, err := writer.Seal(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func TestFleetR12_ReceiptSeal(t *testing.T) {
	t.Run("redacted exact bytes and stable joins", testReceiptProjection)
	t.Run("one publication per identity under contention", testReceiptWriters)
	t.Run("no implicit repair or rollback", testReceiptDamage)
	t.Run("private controller origin", testReceiptOrigin)
}

func testReceiptProjection(t *testing.T) {
	writer, reader := receiptStore(t)
	const secret = "private-bearer"
	const path = "/home/private/project"
	const device = "device-private"
	const commit = "0123456789012345678901234567890123456789"
	fingerprint := strings.Repeat("ab", 32)
	pins := &fv.FleetPins{
		LockPath:       path,
		LockSha256:     fingerprint,
		ToolEntry:      secret,
		DeclarationRef: path,
		CodeRevision: &fv.FleetRevision{
			Commit: commit,
		},
		Runner: &fv.FleetComponent{Version: "v1.2.3", Sha256: fingerprint},
	}
	input := receiptInput("a")
	input.Exercised = &v1.ProofTuple{
		Profiles: []*v1.ProofProfile{{ProjectId: path, Pins: pins, ExclusiveResources: []string{device}}},
	}
	input.Histories = []*v1.ProofHistory{
		{
			RequestId: secret,
			Keys:      []*fv.FleetWorkKey{{Repository: path}},
			Pins:      pins,
			Records: []*fv.FleetRecord{
				{RecordId: "decision", RequestId: secret, Body: &fv.FleetRecord_Ruling{Ruling: &fv.FleetRuling{
					Decision: fv.FleetDecision_FLEET_DECISION_HOLD, Explanation: "raw log dump " + secret}}},
			},
		},
	}
	input.Observations = []*v1.ProofObservation{
		{
			Provenance: liveProof,
			RequestId:  secret,
			ReasonCode: "pressure",
			Machine: &fv.FleetMachine{
				MachineId: "worker-private",
			},
			Fact: &v1.ProofObservation_Device{Device: &v1.ProofDevice{DeviceId: device}},
		},
	}
	sealed := sealInput(t, writer, input)
	if input.Histories[0].RequestId != secret {
		t.Fatal("writer mutated private input")
	}
	dir := filepath.Join(writer.StateDir, receiptDir)
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		content, readErr := os.ReadFile(filepath.Join(dir, file.Name()))
		if readErr != nil {
			t.Fatal(readErr)
		}
		for _, forbidden := range []string{secret, path, device, "worker-private", "raw log dump", "private-key"} {
			if strings.Contains(file.Name()+string(content), forbidden) {
				t.Error("private material persisted")
			}
		}
	}
	stored, err := os.ReadFile(filepath.Join(dir, "a.pb"))
	if err != nil || !bytes.Equal(stored, sealed.Bytes) ||
		sealed.Ref.Sha256 != fmt.Sprintf("%x", sha256.Sum256(stored)) {
		t.Fatalf("not sealed over exact bytes: %v", err)
	}
	var got v1.FleetExercise
	if err = proto.Unmarshal(stored, &got); err != nil {
		t.Fatal(err)
	}
	projected, err := writer.RedactTuple(input.Exercised)
	if err != nil || !proto.Equal(projected, got.Exercised) {
		t.Fatal("independent deployment projection disagrees")
	}
	history, observation := got.Histories[0], got.Observations[0]
	profile := got.Exercised.Profiles[0]
	if !strings.HasPrefix(history.RequestId, "id-") || history.RequestId != observation.RequestId ||
		history.RequestId != history.Records[0].RequestId || history.Keys[0].Repository != profile.ProjectId ||
		profile.ExclusiveResources[0] != observation.GetDevice().DeviceId || profile.ProjectId == history.RequestId ||
		!proto.Equal(
			history.Pins,
			profile.Pins,
		) || profile.Pins.CodeRevision.Commit != commit || profile.Pins.LockSha256 != fingerprint ||
		profile.Pins.Runner.Version != "v1.2.3" || observation.ReasonCode != "pressure" {
		t.Fatal("lost join, fingerprint or reason")
	}
	second := sealInput(t, writer, receiptInput("b"))
	replay := receiptInput("new-id")
	replay.ExerciseId = input.ExerciseId
	if _, err = writer.Seal(t.Context(), replay); !errors.Is(err, errDuplicate) {
		t.Fatalf("resubmitted an older exercise: %v", err)
	}
	latest, err := reader.Latest(t.Context())
	if err != nil || !proto.Equal(latest.Ref, second.Ref) {
		t.Fatalf("latest: %v %v", latest.Ref, err)
	}
	first, err := reader.ByID(t.Context(), "a")
	if err != nil || !bytes.Equal(first.Bytes, stored) || !proto.Equal(first.Ref, sealed.Ref) {
		t.Fatalf("previous ID changed: %v", err)
	}
}

func testReceiptWriters(t *testing.T) {
	type result struct {
		sealed Receipt
		err    error
	}
	for _, collision := range []string{"exercise", "receipt"} {
		for _, mode := range []string{"sequential", "concurrent"} {
			t.Run(collision+"/"+mode, func(t *testing.T) {
				writer, reader := receiptStore(t)
				left, right := receiptInput("left"), receiptInput("right")
				if collision == "exercise" {
					right.ExerciseId = left.ExerciseId
				} else {
					right.ReceiptId = left.ReceiptId
				}
				seal := func(input *v1.FleetExercise) result {
					sealed, err := writer.Seal(t.Context(), input)
					return result{sealed, err}
				}
				var a, b result
				if mode == "sequential" {
					a = seal(left)
					b = seal(right)
				} else {
					start := make(chan struct{})
					done := make(chan result)
					go func() { <-start; done <- seal(left) }()
					close(start)
					b = seal(right)
					a = <-done
				}
				winner, loser := a, b
				if b.err == nil && mode == "concurrent" {
					winner, loser = b, a
				}
				if winner.err != nil || winner.sealed.Ref == nil || loser.sealed.Ref != nil ||
					!errors.Is(loser.err, errDuplicate) {
					t.Fatalf("left: ref=%v err=%v; right: ref=%v err=%v", a.sealed.Ref, a.err, b.sealed.Ref, b.err)
				}
				got, err := reader.Latest(t.Context())
				if err != nil || !proto.Equal(got.Ref, winner.sealed.Ref) ||
					!bytes.Equal(got.Bytes, winner.sealed.Bytes) {
					t.Fatalf("lost winning publication: %v %v", got.Ref, err)
				}
			})
		}
	}
}

func testReceiptOrigin(t *testing.T) {
	writer, reader := receiptStore(t)
	if _, err := reader.Latest(t.Context()); !errors.Is(err, ErrAbsent) {
		t.Fatalf("fresh controller: %v", err)
	}
	if _, err := writer.Seal(t.Context(), prooftest.FourSlots(t)); !errors.Is(err, errSource) {
		t.Fatalf("fixture accepted: %v", err)
	}
	input := receiptInput("mixed")
	input.Observations = []*v1.ProofObservation{{Provenance: v1.ProofProvenance_PROOF_PROVENANCE_SYNTHETIC}}
	if _, err := writer.Seal(t.Context(), input); !errors.Is(err, errSource) {
		t.Fatalf("mixed source accepted: %v", err)
	}
	input.Observations[0].Provenance = liveProof
	input.Observations[0].ProtoReflect().SetUnknown([]byte{0x78, 1})
	if _, err := writer.Seal(t.Context(), input); err == nil {
		t.Fatal("nested unknown field accepted")
	}
	input.Observations = nil
	input.Exercised = &v1.ProofTuple{ScenarioSha256: "secret"}
	if _, err := writer.Seal(t.Context(), input); err == nil {
		t.Fatal("unsafe fingerprint accepted")
	}
	for _, bad := range []string{"", "..", "../x", "a/b", ".ref", "\x00", "a\nb", strings.Repeat("x", 97)} {
		if _, err := reader.ByID(t.Context(), bad); err == nil || errors.Is(err, ErrAbsent) {
			t.Errorf("accepted %q", bad)
		}
		if _, err := writer.Seal(t.Context(), receiptInput(bad)); err == nil {
			t.Errorf("sealed %q", bad)
		}
	}
	files, err := os.ReadDir(reader.StateDir)
	if err != nil || len(files) != 0 {
		t.Fatalf("read or failed projection wrote state: %v %v", files, err)
	}
	if err = os.Mkdir(filepath.Join(reader.StateDir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err = writer.Seal(t.Context(), receiptInput("inside")); err == nil {
		t.Fatal("published inside project")
	}
}

func testReceiptDamage(t *testing.T) {
	for _, damage := range []string{"dangling", "pointer", "rollback", "missing", "unsafe", "tamper", "origin", "protobuf", "fixture", "unredacted", "identity", "symlink", "hardlink", "staging", "directory", "locked"} {
		t.Run(damage, func(t *testing.T) {
			writer, reader := receiptStore(t)
			sealInput(t, writer, receiptInput("a"))
			sealInput(t, writer, receiptInput("b"))
			dir := filepath.Join(reader.StateDir, receiptDir)
			object := filepath.Join(dir, "b.pb")
			ref := filepath.Join(dir, "b.ref")
			latest := filepath.Join(dir, latestName)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			replace := func(path string, data []byte) { must(os.Remove(path)); must(os.WriteFile(path, data, 0o400)) }
			switch damage {
			case "dangling":
				must(os.Remove(object))
			case "pointer":
				replace(latest, []byte("../other"))
			case "rollback":
				data, err := os.ReadFile(filepath.Join(dir, "a.ref"))
				must(err)
				replace(latest, data)
			case "missing":
				must(os.Remove(latest))
			case "unsafe":
				must(os.Chmod(object, 0o644))
			case "tamper":
				replace(object, []byte("modified"))
			case "origin":
				data, err := os.ReadFile(ref)
				must(err)
				data = bytes.ReplaceAll(data, []byte(liveOrigin), []byte("fixture"))
				replace(ref, data)
				replace(latest, data)
			case "protobuf", "fixture", "unredacted", "identity":
				// Even a matching digest cannot authorize the wrong source, projection or identity.
				input := receiptInput("b")
				switch damage {
				case "fixture":
					input.Provenance = v1.ProofProvenance_PROOF_PROVENANCE_SYNTHETIC
				case "unredacted":
					input.Histories = []*v1.ProofHistory{{RequestId: "private"}}
				case "identity":
					input.ExerciseId = "other"
				}
				data, err := proto.MarshalOptions{Deterministic: true}.Marshal(input)
				must(err)
				if damage == "protobuf" {
					data = []byte{0xff}
				}
				replace(object, data)
				pub := publication{2, "exercise-b", "b", checksum(data)}
				replace(ref, pub.reference())
				replace(latest, pub.reference())
			case "symlink":
				must(os.Remove(object))
				must(os.Symlink(filepath.Join(dir, "a.pb"), object))
			case "hardlink":
				must(os.Link(object, filepath.Join(reader.StateDir, "extra")))
			case "staging":
				must(os.WriteFile(filepath.Join(dir, ".publishing"), nil, 0o400))
			case "directory":
				must(os.Rename(dir, dir+"-elsewhere"))
				must(os.Symlink(dir+"-elsewhere", dir))
			case "locked":
				file, err := os.Open(dir)
				must(err)
				defer file.Close()
				must(unix.Flock(int(file.Fd()), unix.LOCK_EX))
			}
			if _, err := reader.Latest(
				t.Context(),
			); err == nil || errors.Is(err, ErrAbsent) ||
				strings.Contains(err.Error(), dir) {
				t.Fatalf("unsafe latest result: %v", err)
			}
			if damage == "pointer" {
				if _, err := reader.ByID(t.Context(), "a"); err != nil {
					t.Fatal("by ID followed latest")
				}
				if _, err := reader.ByID(t.Context(), "unknown"); !errors.Is(err, ErrAbsent) {
					t.Errorf("missing ID: %v", err)
				}
			}
		})
	}
}
