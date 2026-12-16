package enginehost

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewedrecords"
)

// recordsStreamPath and recordsStreamPrivate are the approved path and private member of a records return's stream.
const (
	recordsStreamPath    = "out/records.bin"
	recordsStreamPrivate = "members/reviewed-records-v1"
)

// recordOutput is one logical output: a report output with its exact bytes, or one the report marks missing.
type recordOutput struct {
	name    string
	data    []byte
	missing bool
}

// sampleRecordOutputs are several variable outputs, one empty, one binary, and one the report marks missing.
func sampleRecordOutputs() []recordOutput {
	return []recordOutput{
		{name: "alpha.xml", data: []byte("<a/>")},
		{name: "beta.json", data: []byte(`{"b":2}`)},
		{name: "empty.txt"},
		{name: "gamma.bin", data: bytes.Repeat([]byte{0, 1, 2, 255}, 4096)},
		{name: "skipped.log", missing: true},
	}
}

// presentRecords is the stream a faithful return carries for logical: one record per output the report does not mark missing.
func presentRecords(logical []recordOutput) []recordOutput {
	var out []recordOutput
	for _, item := range logical {
		if !item.missing {
			out = append(out, item)
		}
	}
	return out
}

// recordStream frames records with the codec, exactly as the producer does.
func recordStream(t *testing.T, records []recordOutput) []byte {
	t.Helper()
	var buf bytes.Buffer
	for _, r := range records {
		if err := reviewedrecords.Append(&buf, r.name, r.data); err != nil {
			t.Fatalf("append %q: %v", r.name, err)
		}
	}
	return append([]byte{}, buf.Bytes()...)
}

// rawRecord frames one record by hand, so a test can build framing and names that Append refuses.
func rawRecord(name string, payload []byte) []byte {
	out := make([]byte, 0, 10+len(name)+len(payload))
	out = binary.BigEndian.AppendUint16(out, uint16(len(name)))
	out = binary.BigEndian.AppendUint64(out, uint64(len(payload)))
	out = append(out, name...)
	return append(out, payload...)
}

// reportOutputsFor is the report's output list for logical: each output with its exact size and digest, or marked missing.
func reportOutputsFor(logical []recordOutput) []*v1.ProofRecord_Output {
	var outputs []*v1.ProofRecord_Output
	for _, item := range logical {
		if item.missing {
			outputs = append(outputs, &v1.ProofRecord_Output{
				Run:       reviewedAttempt,
				Name:      item.name,
				Integrity: proofMissing,
			})
			continue
		}
		size := int64(len(item.data))
		outputs = append(outputs, &v1.ProofRecord_Output{
			Run:       reviewedAttempt,
			Name:      item.name,
			Sha256:    digestHex(item.data),
			Size:      &size,
			Integrity: proofIntact,
		})
	}
	return outputs
}

// recordsReturn is a managed return whose report names each logical output by its exact bytes, and whose only returned
// member is a stream holding records. The result and the stream are approved as returned files.
func recordsReturn(
	t *testing.T,
	logical []recordOutput,
	stream []byte,
) ([]fleettransport.ReviewedOutput, map[string][]byte) {
	t.Helper()
	result := proof.RecipeResult{
		Version:           proof.Version,
		DeclarationSHA256: "decl",
		Phase:             "green",
		Manifest:          reviewedManifest("green"),
		Observation: &v1.ProofRecord_Observation{
			AttemptId:  reviewedAttempt,
			ManifestId: "manifest-1",
			Integrity:  proofIntact,
			Coverage:   &v1.ProofRecord_Coverage{Kind: "green", Basis: "base-1"},
			Outputs:    reportOutputsFor(logical),
		},
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	outputs := []fleettransport.ReviewedOutput{
		{
			Path:     "out/result.json",
			Required: true,
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  "result.json",
			MaxBytes: 1 << 20,
		},
		{
			Path:     recordsStreamPath,
			Required: true,
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  recordsStreamPrivate,
			MaxBytes: 1 << 20,
		},
	}
	files := map[string][]byte{"out/result.json": data, recordsStreamPath: stream}
	return outputs, files
}

// checkRecords runs the managed observation over one return.
func checkRecords(
	t *testing.T,
	outputs []fleettransport.ReviewedOutput,
	files map[string][]byte,
) (*physicalCheck, *v1.ProofRecord_Observation, error) {
	t.Helper()
	check := reviewedCheck(t, "green", outputs, files)
	obs := reviewedObservation()
	err := check.projectObservation(t.Context(), obs)
	return check, obs, err
}

// TestRawRecordFramesLikeAppend pins the hand-framed record to the codec's framing, so a test that builds framing by hand
// tests the same bytes the producer writes.
func TestRawRecordFramesLikeAppend(t *testing.T) {
	payload := []byte("payload bytes")
	want := recordStream(t, []recordOutput{{name: "alpha.xml", data: payload}})
	if got := rawRecord("alpha.xml", payload); !bytes.Equal(got, want) {
		t.Fatalf("rawRecord = %x, want the codec's framing %x", got, want)
	}
}

// TestRecordsWalkFailureNamesStream pins that a visit failure inside the records stream names the stream and stays an
// integrity failure.
func TestRecordsWalkFailureNamesStream(t *testing.T) {
	logical := sampleRecordOutputs()
	stream := recordStream(t, append(presentRecords(logical), recordOutput{name: "extra.txt", data: []byte("x")}))
	_, err := reviewedRecordsOutputs(reportOutputsFor(logical), map[string][]byte{reviewedrecords.Name: stream})
	if !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("err = %v, want ErrIntegrity", err)
	}
	if !strings.Contains(err.Error(), reviewedrecords.Name) {
		t.Fatalf("err = %q, want the failing stream %q named", err, reviewedrecords.Name)
	}
}

// TestReviewedReturnRefusalOrder pins which refusal wins when a return is both over its bound and carries an approved
// output that repeats an earlier path: outputs are judged in order, so the bound refusal comes first.
func TestReviewedReturnRefusalOrder(t *testing.T) {
	logical := sampleRecordOutputs()
	outputs, files := recordsReturn(t, logical, recordStream(t, presentRecords(logical)))
	outputs[0].MaxBytes = 1
	outputs = append(outputs, outputs[0])
	_, err := mapReviewedReturn(outputs, files)
	if !errors.Is(err, proof.ErrIntegrity) || errors.Is(err, ErrReviewedAuthority) {
		t.Fatalf("err = %v, want the bound refusal ErrIntegrity before the repeated output", err)
	}
}

func TestReviewedRecordsReturn(t *testing.T) {
	if recordsStreamPrivate != reviewedMembersPrefix+reviewedrecords.Name {
		t.Fatalf("records private %q is not the exact reviewed records member", recordsStreamPrivate)
	}

	t.Run("multiple-variable-outputs-kept-from-stream", func(t *testing.T) {
		logical := sampleRecordOutputs()
		outputs, files := recordsReturn(t, logical, recordStream(t, presentRecords(logical)))
		check, obs, err := checkRecords(t, outputs, files)
		if err != nil {
			t.Fatalf("records return: %v", err)
		}
		got := keptByPath(check)
		for _, item := range presentRecords(logical) {
			if want := digestHex(item.data) + "/" + artifactKept; got[item.name] != want {
				t.Fatalf("%s kept as %q, want %q", item.name, got[item.name], want)
			}
		}
		if want := digestHex(files["out/result.json"]) + "/" + artifactKept; got["result"] != want {
			t.Fatalf("result kept as %q, want %q", got["result"], want)
		}
		if len(got) != len(presentRecords(logical))+1 {
			t.Fatalf("kept %d artifacts, want the records and the result: %v", len(got), got)
		}
		if len(obs.Coverage.Gaps) != 1 || obs.Coverage.Gaps[0] != "missing artifact: skipped.log" {
			t.Fatalf("gaps = %v, want the marked-missing output only", obs.Coverage.Gaps)
		}
	})

	t.Run("empty-stream-accepted-when-every-output-is-missing", func(t *testing.T) {
		logical := []recordOutput{{name: "skipped.log", missing: true}}
		outputs, files := recordsReturn(t, logical, nil)
		check, _, err := checkRecords(t, outputs, files)
		if err != nil {
			t.Fatalf("empty stream: %v", err)
		}
		if got := keptByPath(check); len(got) != 1 || got["result"] == "" {
			t.Fatalf("kept = %v, want the result only", got)
		}
	})

	t.Run("near-miss-private-is-an-ordinary-member", func(t *testing.T) {
		// A stream under a different private name is not unpacked: its bytes are one ordinary member, kept whole.
		packed := recordStream(t, sampleRecordOutputs()[:2])
		logical := []recordOutput{{name: "reviewed-records-v2", data: packed}}
		outputs, files := recordsReturn(t, logical, nil)
		outputs[1].Private = "members/reviewed-records-v2"
		files[recordsStreamPath] = packed
		check, _, err := checkRecords(t, outputs, files)
		if err != nil {
			t.Fatalf("ordinary member: %v", err)
		}
		if got := keptByPath(check)["reviewed-records-v2"]; got != digestHex(packed)+"/"+artifactKept {
			t.Fatalf("ordinary member kept as %q, want whole bytes", got)
		}
	})

	t.Run("refused", func(t *testing.T) {
		samples := sampleRecordOutputs()
		alpha, beta, gamma := samples[0], samples[1], samples[3]
		present := presentRecords(samples)
		cases := []struct {
			name   string
			stream []recordOutput
			raw    []byte
			mutate func(outputs []fleettransport.ReviewedOutput, files map[string][]byte) []fleettransport.ReviewedOutput
			want   error
		}{
			{
				name:   "substituted-record-bytes",
				stream: []recordOutput{{name: "alpha.xml", data: []byte("<b/>")}, beta, gamma},
				want:   proof.ErrIntegrity,
			},
			{
				name:   "record-size-differs-from-report",
				stream: []recordOutput{alpha, {name: "beta.json", data: []byte(`{"b":2} `)}, gamma},
				want:   proof.ErrIntegrity,
			},
			{
				name:   "omitted-record",
				stream: []recordOutput{alpha, beta, gamma},
				want:   proof.ErrIntegrity,
			},
			{
				name:   "all-records-omitted",
				stream: nil,
				want:   proof.ErrIntegrity,
			},
			{
				name: "unexpected-record",
				stream: append(
					append([]recordOutput{}, present...),
					recordOutput{name: "extra.txt", data: []byte("x")},
				),
				want: proof.ErrIntegrity,
			},
			{
				name: "record-for-output-marked-missing",
				stream: append(
					append([]recordOutput{}, present...),
					recordOutput{name: "skipped.log", data: []byte("x")},
				),
				want: proof.ErrIntegrity,
			},
			{
				name:   "duplicate-record",
				stream: append(append([]recordOutput{}, present...), alpha),
				want:   proof.ErrIntegrity,
			},
			{
				name: "conflicting-duplicate-record",
				stream: append(
					append([]recordOutput{}, present...),
					recordOutput{name: "alpha.xml", data: []byte("<b/>")},
				),
				want: proof.ErrIntegrity,
			},
			{
				name:   "reserved-result-record",
				stream: present,
				raw:    rawRecord("result", []byte("{}")),
				want:   proof.ErrIntegrity,
			},
			{
				name:   "truncated-payload",
				stream: present,
				mutate: func(outputs []fleettransport.ReviewedOutput, files map[string][]byte) []fleettransport.ReviewedOutput {
					stream := files[recordsStreamPath]
					files[recordsStreamPath] = stream[:len(stream)-1]
					return outputs
				},
				want: proof.ErrIntegrity,
			},
			{
				name:   "trailing-junk",
				stream: present,
				mutate: func(outputs []fleettransport.ReviewedOutput, files map[string][]byte) []fleettransport.ReviewedOutput {
					files[recordsStreamPath] = append(files[recordsStreamPath], 0x01)
					return outputs
				},
				want: proof.ErrIntegrity,
			},
			{
				name:   "stream-absent",
				stream: present,
				mutate: func(outputs []fleettransport.ReviewedOutput, files map[string][]byte) []fleettransport.ReviewedOutput {
					outputs[1].Required = false
					delete(files, recordsStreamPath)
					return outputs
				},
				want: proof.ErrIntegrity,
			},
			{
				name:   "extra-returned-file",
				stream: present,
				mutate: func(outputs []fleettransport.ReviewedOutput, files map[string][]byte) []fleettransport.ReviewedOutput {
					files["out/extra.bin"] = []byte("x")
					return outputs
				},
				want: proof.ErrIntegrity,
			},
			{
				name:   "extra-approved-member",
				stream: present,
				mutate: func(outputs []fleettransport.ReviewedOutput, files map[string][]byte) []fleettransport.ReviewedOutput {
					files["out/extra.bin"] = []byte("x")
					return append(outputs, fleettransport.ReviewedOutput{
						Path:     "out/extra.bin",
						Delivery: wire.Delivery_DELIVERY_RETURN,
						Private:  "members/extra.bin",
						MaxBytes: 1 << 20,
					})
				},
				want: ErrReviewedAuthority,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				stream := append(recordStream(t, tc.stream), tc.raw...)
				outputs, files := recordsReturn(t, sampleRecordOutputs(), stream)
				if tc.mutate != nil {
					outputs = tc.mutate(outputs, files)
				}
				if _, _, err := checkRecords(t, outputs, files); !errors.Is(err, tc.want) {
					t.Fatalf("err = %v, want %v", err, tc.want)
				}
			})
		}
	})
}
