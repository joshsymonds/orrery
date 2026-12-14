package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest/joinedtest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestFleetR12_VerifyCLI(t *testing.T)        { fleetCLIProof(t, "R12", "worktree-cleanup") }
func TestFleetR10_OracleReceiptCLI(t *testing.T) { fleetCLIProof(t, "R10", "oracle-driver") }
func TestFleetR11_StrictReceiptCLI(t *testing.T) { fleetCLIProof(t, "R11", "test-mode") }

func fleetCLIProof(t *testing.T, requirement, damage string) {
	t.Helper()
	args := []string{"verify", "--latest-receipt", "--allow-absent"}
	if requirement != "R12" {
		args = append(args, "--requirement", requirement)
	}
	for _, broken := range []bool{false, true} {
		rig := joinedtest.New(t)
		if broken {
			rig.Damage(requirement)
		}
		cfg := enginehost.ServeConfig{CommandRuns: rig.Commands()}
		enginehost.InstallFleetProof(&cfg, rig.Dir)
		rig.Serve(t, cfg)
		call := func(ok bool, argv ...string) string {
			t.Helper()
			before := rig.Submitted.Load()
			var out, stderr bytes.Buffer
			code := run(append([]string{"fleet"}, argv...), nil, &out, &stderr, rig.Getenv)
			if (code == 0) != ok || (!ok && strings.Contains(out.String(), "no receipt")) ||
				strings.Contains(out.String()+stderr.String(), "/private/") {
				t.Fatalf(
					"%v code=%d err=%s output=%s",
					argv,
					code,
					stderr.String(),
					out.String()[max(0, out.Len()-1100):],
				)
			}
			if argv[0] == "verify" && before != rig.Submitted.Load() {
				t.Fatal("verification launched work")
			}
			return out.String()
		}
		if !strings.Contains(call(true, args...), requirement+": no receipt") {
			t.Fatal("unlabelled absence")
		}
		call(false, "verify", "--latest-receipt")
		call(false, "verify", "--latest-receipt", "--allow-absent", "--requirement", "R12")
		published := call(true, "exercise", rig.Request.Scenario.ScenarioId, rig.Request.ExerciseId)
		if int(rig.Submitted.Load()) != len(rig.Requests) || rig.Losses.Load() != 1 || rig.Probes.Load() != 1 {
			t.Fatalf("not submitted through scenario: %s", published)
		}
		if broken {
			result := call(false, args...)
			if !strings.Contains(result, damage) || strings.Contains(result, "sealed_base64=") ||
				requirement == "R11" && !strings.Contains(result, "test-counts") {
				t.Fatalf("missing %s finding", damage)
			}
			t.Logf("%s rejected separately sealed damage: %s", requirement, damage)
			continue
		}
		output := call(true, args...)
		for _, want := range []string{requirement + " fleet verification", "verdict=Proven", "delivered=", "deployed=", "request=", "attempt lease=", "wall_usec=", "result=", "actual_usd_micros=", "retired=true", "fork_verified=true", "exclusive_device=", "strict=true", "passed=1 failed=0 skipped=0", "relocation_denied=true fallback=false transferred=false"} {
			if !strings.Contains(output, want) {
				t.Errorf("missing %s", want)
			}
		}
		_, encoded, found := strings.Cut(output, "sealed_base64=")
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
		if !found || err != nil || bytes.Contains(raw, []byte("/private/")) ||
			bytes.Contains(raw, []byte("existing-tool")) {
			t.Fatal("missing or unsafe seal")
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(raw))
		if !strings.Contains(output, "receipt="+rig.Request.ExerciseId+" sha256="+digest) ||
			!strings.Contains(published, digest) {
			t.Fatal("exercise and CLI digests differ")
		}
		table, err := newToolTable(globals{}, rig.Getenv)
		if err != nil {
			t.Fatal(err)
		}
		result, err := table.Call(
			t.Context(),
			"fleet_receipt_get",
			json.RawMessage(fmt.Sprintf(`{"receiptId":%q}`, rig.Request.ExerciseId)),
		)
		if err != nil || result.IsError || len(result.Content) != 1 {
			t.Fatalf("step tool: %v %v", err, result)
		}
		var first v1.GetFleetReceiptResponse
		if protojson.Unmarshal([]byte(result.Content[0].Text), &first) != nil ||
			first.GetReceipt().GetSha256() != digest ||
			!bytes.HasPrefix(raw, first.Page) {
			t.Fatal("step tool and CLI seal differ")
		}
		t.Logf(
			"%s fixture: all %d submissions, sealed digest=%s, complete timeline and contributions",
			requirement,
			rig.Submitted.Load(),
			digest,
		)
		changed := proto.CloneOf(rig.Scenario.Tuple)
		changed.Deployment.Sha256 = prooftest.Digest("updated")
		rig.Deploy(t, changed)
		if !strings.Contains(call(false, args...), "stale-installation") {
			t.Fatal("did not compare current pins")
		}
		rig.Deploy(t, rig.Scenario.Tuple)
		replaceFleetSource(t, rig, raw, digest)
		call(false, args...)
		if err := os.Remove(filepath.Join(rig.Dir, "fleet-receipts", "latest")); err != nil {
			t.Fatal(err)
		}
		call(false, args...)
		t.Log(
			"explicit build-only absence; stale deployment, synthetic provenance and damaged publication refused; zero read submissions",
		)
	}
}

// Even consistent private references and a recomputed digest cannot turn an
// explicitly synthetic exercise into a live receipt.
func replaceFleetSource(t *testing.T, rig *joinedtest.Rig, raw []byte, digest string) {
	t.Helper()
	var exercise v1.FleetExercise
	if err := proto.Unmarshal(raw, &exercise); err != nil {
		t.Fatal(err)
	}
	exercise.Provenance = prooftest.Synthetic
	for _, obs := range exercise.Observations {
		obs.Provenance = prooftest.Synthetic
	}
	data, err := (proto.MarshalOptions{Deterministic: true}).Marshal(&exercise)
	if err != nil {
		t.Fatal(err)
	}
	newDigest := fmt.Sprintf("%x", sha256.Sum256(data))
	for _, name := range []string{exercise.ReceiptId + ".pb", exercise.ReceiptId + ".ref", "latest"} {
		path := filepath.Join(rig.Dir, "fleet-receipts", name)
		if !strings.HasSuffix(name, ".pb") {
			previous, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			data = bytes.ReplaceAll(previous, []byte(digest), []byte(newDigest))
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0400); err != nil {
			t.Fatal(err)
		}
	}
}
