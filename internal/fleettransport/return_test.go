package fleettransport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

const (
	canary     = "protected-canary-value"
	multiline  = "first-private-line\nsecond-private-line"
	reportPath = "reports/result.bin"
	dumpPath   = "error.dump"
	outbound   = wire.Delivery_DELIVERY_RETURN
)

func TestFleetR7_Return(t *testing.T) {
	t.Run("live-reconnect-and-verified-publication", testVerifiedReturn)
	t.Run("path-and-file-attacks", testReturnPaths)
	t.Run("private-local-denied-and-zero", testReturnPolicy)
	t.Run("mixed-dump-policy", testMixedReturn)
	t.Run("independent-import-checks", testReturnImport)
	t.Run("interrupted-import-and-reclamation", testReturnRollback)
	t.Run("storage-and-content-substitution", testReturnSubstitution)
}

type returnFixture struct {
	Installed
	Observation
	worker, caller string
}

func checkReturn(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal("unexpected return operation failure")
	}
}

func rejectReturn(t *testing.T, label string, err error) {
	t.Helper()
	if err == nil || strings.Contains(err.Error(), canary) {
		t.Fatalf("%s: accepted or disclosed private material", label)
	}
	t.Logf("rejected %s", label)
}

func returnDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func returnCase(t *testing.T, limit int64) *returnFixture {
	t.Helper()
	fence := protocolFence()
	manifest := &wire.Manifest{
		Pins: &fleetv1.FleetPins{
			CodeRevision: &fleetv1.FleetRevision{Commit: "source"},
			LockPath:     "flake.lock",
			LockSha256:   strings.Repeat("b", 64),
		},
		Tree:                ".",
		InstalledTreeSha256: strings.Repeat("c", 64),
		Tool:                &wire.Tool{ClosureSha256: strings.Repeat("d", 64)},
		Comparison:          &wire.Comparison{Base: &fleetv1.FleetRevision{Commit: "base"}},
		Outputs: &wire.OutputPolicy{
			MaxBytes: proto.Int64(limit),
			Files:    outbound,
			Dumps:    outbound,
			Outputs: []*wire.Output{
				{
					Path:     reportPath,
					Required: true,
					Delivery: outbound,
				},
				{Path: dumpPath, Dump: true, Delivery: outbound},
			},
		},
	}
	policy := Policy{
		Redactions: [][]byte{[]byte(canary), []byte(multiline)},
		Tool:       ToolConfig{ClosureSHA256: manifest.Tool.ClosureSha256, LockSHA256: manifest.Pins.LockSha256},
		Outputs: fleet.Outputs{
			MaxBytes: limit,
			Paths:    []string{reportPath, dumpPath},
			Return:   fleet.DeliveryReturn,
			Dump:     fleet.DeliveryReturn,
		},
	}
	root := t.TempDir()
	reports := filepath.Join(root, "outputs")
	checkReturn(t, os.Mkdir(reports, 0o700))
	fixture := &returnFixture{
		Installed: Installed{
			Workspace:  Workspace{Plan: Plan{Fence: fence, Manifest: manifest}, Root: root, Policy: policy},
			Reports:    reports,
			TreeSHA256: manifest.InstalledTreeSha256,
		},
		Observation: Observation{
			Scope: Scope{Fence: fence, ID: "scope", Incarnation: "instance"},
			Empty: true,
			State: ScopeExited,
			Result: &fleetv1.FleetResult{
				Machine:     fence.Machine,
				AttemptId:   fence.AttemptId,
				LeaseId:     fence.LeaseId,
				Outcome:     fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED,
				ExitStatus:  proto.Int32(75),
				Explanation: "failed " + canary,
			},
			Readings: &fleetv1.FleetReadings{
				Machine:   fence.Machine,
				AttemptId: fence.AttemptId,
				WallUsec:  proto.Int64(0),
			},
		},
		worker: filepath.Join(root, "private-worker"),
		caller: filepath.Join(root, "private-controller"),
	}
	fixture.bind(t)
	return fixture
}

func (f *returnFixture) bind(t *testing.T) {
	t.Helper()
	digest, err := ManifestSHA256(f.Workspace.Plan.Manifest)
	checkReturn(t, err)
	f.Workspace.Plan.Fence.ManifestSha256 = digest
}

func (f *returnFixture) file(t *testing.T, name string, data []byte) {
	t.Helper()
	path := filepath.Join(f.Reports, name)
	checkReturn(t, os.MkdirAll(filepath.Dir(path), 0o700))
	checkReturn(t, os.WriteFile(path, data, 0o600))
}

func (f *returnFixture) spool(t *testing.T) Spool {
	t.Helper()
	spool, err := NewEgress().Open(t.Context(), f.Workspace, f.worker)
	checkReturn(t, err)
	t.Cleanup(func() { checkReturn(t, spool.Close()) })
	return spool
}

func (f *returnFixture) begin(t *testing.T, observer Observer) Import {
	t.Helper()
	in, err := NewResultStore(f.caller).Begin(t.Context(), f.Workspace.Plan, f.Workspace.Policy, observer)
	checkReturn(t, err)
	t.Cleanup(func() { checkReturn(t, in.Close()) })
	return in
}

type returnObserver struct {
	fence *wire.Fence
	data  map[wire.Channel][]byte
	pulse *fleetv1.FleetReadings
}

func (o *returnObserver) Progress(_ context.Context, fence *wire.Fence, packet *wire.Progress) error {
	if !proto.Equal(fence, o.fence) || packet.Offset != int64(len(o.data[packet.Channel])) {
		return errors.New("progress gap or wrong owner")
	}
	o.data[packet.Channel] = append(o.data[packet.Channel], packet.Redacted...)
	return nil
}

func (o *returnObserver) Pulse(_ context.Context, fence *wire.Fence, sample *fleetv1.FleetReadings) error {
	if !proto.Equal(fence, o.fence) {
		return errors.New("wrong pulse owner")
	}
	o.pulse = sample
	return nil
}

func checkNoLeak(t *testing.T, root string) {
	t.Helper()
	checkReturn(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		for _, secret := range []string{canary, "first-private-line", "second-private-line", "pem-body-canary", "header-canary", "ghp_012345678901234567890"} {
			if bytes.Contains(data, []byte(secret)) {
				return errors.New("unsafe spool")
			}
		}
		return err
	}))
}

func writeGuarded(t *testing.T, out io.Writer, data string) {
	t.Helper()
	for _, value := range []byte(data) {
		n, err := out.Write([]byte{value})
		checkReturn(t, err)
		if n != 1 {
			t.Fatal("short guarded write")
		}
	}
}

func testVerifiedReturn(t *testing.T) {
	ctx := t.Context()
	fixture := returnCase(t, 1<<20)
	report := bytes.Repeat([]byte{0, 255, 1, 2}, 20000)
	fixture.file(t, reportPath, report)
	fixture.file(t, dumpPath, []byte("stack\n"+canary+"\nend"))
	spool := fixture.spool(t)
	streams := spool.Streams()
	fence := fixture.Workspace.Plan.Fence
	view := &returnObserver{fence: fence, data: make(map[wire.Channel][]byte)}
	in := fixture.begin(t, view)
	writeGuarded(t, streams.Stdout, "start\nghp_012345")
	writeGuarded(t, streams.Stderr, "Authorization: header-ca")
	writeGuarded(t, streams.Diagnostic, "before\n-----BEGIN PRIVATE KEY-----\npem-body-canary\n")
	checkReturn(t, streams.Pulse(ctx, fixture.Readings))
	checkReturn(t, spool.Replay(ctx, nil, in))
	cursor := in.Cursor()
	if cursor.StdoutOffset != 6 || cursor.StderrOffset != 0 || cursor.DiagnosticOffset != 7 ||
		!proto.Equal(view.pulse, fixture.Readings) {
		t.Fatal("live safe prefix, pulse or cursor mismatch")
	}
	checkNoLeak(t, fixture.worker)
	checkReturn(t, in.Close())
	writeGuarded(t, streams.Stdout, "678901234567890\n"+multiline+"\nend")
	writeGuarded(t, streams.Stderr, "nary\nsafe\n")
	writeGuarded(t, streams.Diagnostic, "-----END PRIVATE KEY-----\nafter: "+canary+"\n")
	receipt, err := spool.Finish(ctx, fixture.Installed, fixture.Observation)
	checkReturn(t, err)
	if receipt.Result.GetExitStatus() != 75 || receipt.Result.Explanation != "failed [redacted]" ||
		receipt.Readings.WallUsec == nil ||
		receipt.Readings.CpuUsec != nil ||
		!proto.Equal(receipt.Base, fixture.Workspace.Plan.Manifest.Comparison.Base) ||
		receipt.InstalledTreeSha256 != fixture.TreeSHA256 ||
		receipt.ClosureSha256 != fixture.Workspace.Policy.Tool.ClosureSHA256 {
		t.Fatal("status, measurement presence, failure or pins differ")
	}
	checkReturn(t, spool.Close())
	spool = fixture.spool(t)
	in = fixture.begin(t, view)
	if !proto.Equal(cursor, in.Cursor()) {
		t.Fatal("lost durable cursor")
	}
	checkReturn(t, spool.Replay(ctx, in.Cursor(), in))
	checkReturn(t, in.Accept(ctx, receipt))
	for _, want := range []struct {
		channel wire.Channel
		blob    *wire.Blob
		text    string
	}{
		{wire.Channel_CHANNEL_STDOUT, receipt.Stdout, "start\n[redacted]\n[redacted]\nend"},
		{wire.Channel_CHANNEL_STDERR, receipt.Stderr, "Authorization: [redacted]\nsafe\n"},
		{wire.Channel_CHANNEL_DIAGNOSTIC, receipt.Diagnostic, "before\n[redacted]\nafter: [redacted]\n"},
	} {
		data := view.data[want.channel]
		if string(data) != want.text || returnDigest(data) != want.blob.Sha256 ||
			int64(len(data)) != want.blob.SizeBytes {
			t.Fatalf("redacted stream mismatch on channel %d", want.channel)
		}
		t.Logf(
			"live and reconnected caller channel=%d redacted bytes=%d sha256=%s match",
			want.channel,
			len(data),
			returnDigest(data),
		)
	}
	stage := transferResults(t, spool, in, fence, receipt)
	checkReturn(t, in.Close())
	checkNoLeak(t, fixture.worker)
	checkNoLeak(t, fixture.caller)
	t.Log(
		"split token, literal, multiline PEM, header, failure and dump canaries absent from both spools; status, measurement and pins matched",
	)
	verifyPublished(
		t,
		fixture,
		stage,
		map[string][]byte{reportPath: report, dumpPath: []byte("stack\n[redacted]\nend")},
	)
}

func transferResults(t *testing.T, spool Spool, in Import, fence *wire.Fence, receipt *wire.Receipt) Staged {
	t.Helper()
	ctx := t.Context()
	digest, err := ReceiptSHA256(fence, receipt)
	checkReturn(t, err)
	for _, artifact := range receipt.Artifacts {
		request := &wire.Collect{ReceiptSha256: digest, Sha256: artifact.Evidence.Sha256}
		checkReturn(t, spool.Collect(ctx, request, func(chunk *wire.Chunk) error { return in.WriteChunk(ctx, chunk) }))
	}
	stage, err := in.Seal(ctx)
	checkReturn(t, err)
	if stage.ReceiptSHA256 != digest || !proto.Equal(receipt, stage.Receipt) || !proto.Equal(stage.Fence, fence) {
		t.Fatal("staged provenance differs")
	}
	return stage
}

func returnCommit(stage Staged) Committed {
	return Committed{
		Fence:   stage.Fence,
		Receipt: stage.Receipt,
		Result: &fleetv1.FleetRecord{
			RequestId: stage.Fence.RequestId,
			RecordId:  "result",
			Evidence:  stage.Evidence,
			Body:      &fleetv1.FleetRecord_Result{Result: stage.Receipt.Result},
		},
		Readings: &fleetv1.FleetRecord{
			RequestId: stage.Fence.RequestId,
			RecordId:  "sample",
			Body:      &fleetv1.FleetRecord_Readings{Readings: stage.Receipt.Readings},
		},
	}
}

func verifyPublished(t *testing.T, fixture *returnFixture, stage Staged, expected map[string][]byte) {
	t.Helper()
	ctx := t.Context()
	commit := returnCommit(stage)
	store := NewResultStore(fixture.caller)
	if len(stage.Evidence) != len(expected) {
		t.Fatal("wrong artifact membership")
	}
	in := fixture.begin(t, nil)
	checkReturn(t, in.Accept(ctx, stage.Receipt))
	again, err := in.Seal(ctx)
	checkReturn(t, err)
	if again.ReceiptSHA256 != stage.ReceiptSHA256 {
		t.Fatal("duplicate return changed identity")
	}
	checkReturn(t, in.Close())
	journal := &returnJournal{
		history: fleet.History{
			Request: &fleetv1.FleetRequest{RequestId: commit.Fence.RequestId},
			Records: []*fleetv1.FleetRecord{commit.Result},
		},
	}
	rejectReturn(t, "reclamation after committed return", store.Reclaim(ctx, commit.Fence, journal))
	for index, artifact := range stage.Receipt.Artifacts {
		ref := stage.Evidence[index]
		reader, readErr := store.Open(ctx, commit, ref.ArtifactId)
		checkReturn(t, readErr)
		data, readErr := io.ReadAll(reader)
		checkReturn(t, readErr)
		checkReturn(t, reader.Close())
		if !bytes.Equal(data, expected[artifact.Output.Path]) || ref.Sha256 != returnDigest(data) ||
			ref.SizeBytes != int64(len(data)) {
			t.Fatal("committed artifact does not match")
		}
		t.Logf(
			"duplicate return stable; caller-visible report/artifact dump=%t bytes=%d sha256=%s match",
			artifact.Output.Dump,
			len(data),
			ref.Sha256,
		)
	}
	ref := stage.Evidence[0]
	wrong := commit
	wrong.Result = proto.CloneOf(commit.Result)
	wrong.Result.Evidence = nil
	_, err = store.Open(ctx, wrong, ref.ArtifactId)
	rejectReturn(t, "unreferenced evidence", err)
	path := filepath.Join(fixture.caller, returnDigest(protocolPayload(t, stage.Fence)), "blob-"+ref.Sha256)
	checkReturn(t, os.WriteFile(path, bytes.Repeat([]byte("!"), int(ref.SizeBytes)), 0o600))
	_, err = store.Open(ctx, commit, ref.ArtifactId)
	rejectReturn(t, "same-length committed corruption", err)
}

func testReturnPaths(t *testing.T) {
	ctx := t.Context()
	for _, name := range []string{"../escape", "/absolute", "reports//x", "reports/../x", ".git/config", "reports\\x", "reports/*", reportPath, "reports", "core.42"} {
		fixture := returnCase(t, 100)
		fixture.Workspace.Policy.Outputs.Paths = append(fixture.Workspace.Policy.Outputs.Paths, name)
		fixture.Workspace.Plan.Manifest.Outputs.Outputs = append(
			fixture.Workspace.Plan.Manifest.Outputs.Outputs,
			&wire.Output{Path: name, Delivery: outbound},
		)
		fixture.bind(t)
		_, err := NewEgress().Open(ctx, fixture.Workspace, fixture.worker)
		_, other := NewResultStore(fixture.caller).Begin(ctx, fixture.Workspace.Plan, fixture.Workspace.Policy, nil)
		if err == nil || other == nil {
			t.Fatal("unsafe, duplicate, ancestor or disguised dump path passed policy")
		}
	}
	t.Log(
		"both endpoints rejected escaping, absolute, duplicate, aliasing, reserved, wildcard and disguised dump paths",
	)
	for _, kind := range []string{"missing required", "unlisted", "leaf symlink", "ancestor symlink", "hard link", "fifo", "exact report credential", "disguised binary dump"} {
		fixture := returnCase(t, 100)
		path := filepath.Join(fixture.Reports, reportPath)
		outside := filepath.Join(fixture.Workspace.Root, "result.bin")
		checkReturn(t, os.WriteFile(outside, []byte("normal"), 0o600))
		checkReturn(t, os.Mkdir(filepath.Dir(path), 0o700))
		switch kind {
		case "unlisted":
			fixture.file(t, reportPath, nil)
			fixture.file(t, "extra", nil)
		case "leaf symlink":
			checkReturn(t, os.Symlink(outside, path))
		case "ancestor symlink":
			checkReturn(t, os.Remove(filepath.Dir(path)))
			checkReturn(t, os.Symlink(fixture.Workspace.Root, filepath.Dir(path)))
		case "hard link":
			checkReturn(t, os.Link(outside, path))
		case "fifo":
			checkReturn(t, unix.Mkfifo(path, 0o600))
		case "exact report credential":
			fixture.file(t, reportPath, []byte(canary))
		case "disguised binary dump":
			fixture.file(t, reportPath, []byte("MDMPbytes"))
		}
		_, err := fixture.spool(t).Finish(ctx, fixture.Installed, fixture.Observation)
		rejectReturn(t, kind, err)
	}
	fixture := returnCase(t, 100)
	outside := t.TempDir()
	checkReturn(t, os.Symlink(outside, fixture.caller))
	_, err := NewResultStore(
		filepath.Join(fixture.caller, "child"),
	).Begin(ctx, fixture.Workspace.Plan, fixture.Workspace.Policy, nil)
	rejectReturn(t, "caller staging symlink ancestor", err)
	entries, err := os.ReadDir(outside)
	checkReturn(t, err)
	if len(entries) != 0 {
		t.Fatal("wrote through caller symlink")
	}
}

func testReturnPolicy(t *testing.T) {
	ctx := t.Context()
	fixture := returnCase(t, 32)
	outputs := fixture.Workspace.Plan.Manifest.Outputs
	outputs.Files, outputs.Dumps = wire.Delivery_DELIVERY_LOCAL, wire.Delivery_DELIVERY_LOCAL
	for _, item := range outputs.Outputs {
		item.Delivery = outputs.Files
	}
	fixture.bind(t)
	fixture.file(t, reportPath, []byte(canary))
	spool := fixture.spool(t)
	for _, sink := range []io.Writer{spool.Streams().Stdout, spool.Streams().Stderr, spool.Streams().Diagnostic} {
		writeGuarded(t, sink, canary+"\n")
	}
	receipt, err := spool.Finish(ctx, fixture.Installed, fixture.Observation)
	checkReturn(t, err)
	if len(receipt.Artifacts) != 0 || receipt.Result.Explanation != "" || receipt.Stdout.SizeBytes != 0 ||
		receipt.Stderr.SizeBytes != 0 ||
		receipt.Diagnostic.SizeBytes != 0 {
		t.Fatal("local-only bytes escaped")
	}
	digest, err := ReceiptSHA256(fixture.Workspace.Plan.Fence, receipt)
	checkReturn(t, err)
	rejectReturn(
		t,
		"local content via collection",
		spool.Collect(
			ctx,
			&wire.Collect{ReceiptSha256: digest, Sha256: returnDigest([]byte(canary))},
			func(*wire.Chunk) error { t.Fatal("sent local content"); return nil },
		),
	)
	checkNoLeak(t, fixture.worker)
	t.Log("local status retained, stdout/stderr/diagnostic/failure and artifacts exported bytes=0")
	for _, kind := range []string{"private dump deny", "private path", "private ceiling", "missing ceiling", "private return local", "tool pin"} {
		fixture = returnCase(t, 100)
		policy := &fixture.Workspace.Policy
		switch kind {
		case "private dump deny":
			policy.Outputs.Dump = fleet.DeliveryDeny
		case "private path":
			policy.Outputs.Paths = policy.Outputs.Paths[:1]
		case "private ceiling":
			policy.Outputs.MaxBytes--
		case "missing ceiling":
			fixture.Workspace.Plan.Manifest.Outputs.MaxBytes = nil
			fixture.bind(t)
		case "private return local":
			policy.Outputs.Return = fleet.DeliveryLocal
		case "tool pin":
			policy.Tool.ClosureSHA256 = strings.Repeat("a", 64)
		}
		_, err = NewResultStore(fixture.caller).Begin(ctx, fixture.Workspace.Plan, *policy, nil)
		rejectReturn(t, kind, err)
	}
	for _, limit := range []int64{0, 5, 6} {
		fixture = returnCase(t, limit)
		fixture.file(t, reportPath, []byte("abc"))
		fixture.file(t, dumpPath, []byte("def"))
		_, err = fixture.spool(t).Finish(ctx, fixture.Installed, fixture.Observation)
		if limit == 6 {
			checkReturn(t, err)
			t.Log("aggregate including dump bytes=6 exact ceiling accepted")
		} else {
			rejectReturn(t, fmt.Sprintf("aggregate including dump bytes=6 cap=%d", limit), err)
		}
	}
	fixture = returnCase(t, 0)
	fixture.file(t, reportPath, nil)
	spool = fixture.spool(t)
	receipt, err = spool.Finish(ctx, fixture.Installed, fixture.Observation)
	checkReturn(t, err)
	in := fixture.begin(t, nil)
	oversized := proto.CloneOf(receipt)
	oversized.Artifacts[0].Evidence.SizeBytes = 1
	oversized.Artifacts[0].Evidence.Sha256 = returnDigest([]byte("x"))
	rejectReturn(t, "positive inbound size at zero cap", in.Accept(ctx, oversized))
	checkReturn(t, in.Accept(ctx, receipt))
	transferResults(t, spool, in, fixture.Workspace.Plan.Fence, receipt)
	t.Log("zero cap accepted empty required file without chunks")
}

func testReturnImport(t *testing.T) {
	ctx := t.Context()
	fixture := returnCase(t, math.MaxInt64)
	fixture.file(t, reportPath, []byte("value"))
	fixture.file(t, dumpPath, []byte("log"))
	receipt, err := fixture.spool(t).Finish(ctx, fixture.Installed, fixture.Observation)
	checkReturn(t, err)
	in := fixture.begin(t, nil)
	for _, kind := range []string{"duplicate path", "missing required", "unlisted path", "escape path", "downgraded dump", "negative size", "aggregate overflow", "foreign evidence", "wrong attempt", "wrong lease", "wrong machine", "wrong measurement", "wrong base", "wrong closure", "wrong tree", "unsafe failure", "stream digest"} {
		bad := proto.CloneOf(receipt)
		item := bad.Artifacts[0]
		switch kind {
		case "duplicate path":
			bad.Artifacts = append(bad.Artifacts, item)
		case "missing required":
			bad.Artifacts = bad.Artifacts[:1]
		case "unlisted path":
			item.Output.Path = "unlisted"
		case "escape path":
			item.Output.Path = "../output"
		case "downgraded dump":
			item.Output.Dump = false
		case "negative size":
			item.Evidence.SizeBytes = -1
		case "aggregate overflow":
			item.Evidence.SizeBytes = math.MaxInt64
		case "foreign evidence":
			item.Evidence.ArtifactId = "foreign"
		case "wrong attempt":
			bad.Result.AttemptId = "other"
		case "wrong lease":
			bad.Result.LeaseId = "other"
		case "wrong machine":
			bad.Result.Machine.Incarnation = "other"
		case "wrong measurement":
			bad.Readings.AttemptId = "other"
		case "wrong base":
			bad.Base.Commit = "other"
		case "wrong closure":
			bad.ClosureSha256 = strings.Repeat("a", 64)
		case "wrong tree":
			bad.InstalledTreeSha256 = strings.Repeat("a", 64)
		case "unsafe failure":
			bad.Result.Explanation = canary
		case "stream digest":
			bad.Stdout.Sha256 = returnDigest([]byte("forged"))
		}
		rejectReturn(t, "import "+kind, in.Accept(ctx, bad))
	}
	checkReturn(t, in.Accept(ctx, receipt))
	ref := receipt.Artifacts[0].Evidence
	for _, chunk := range []*wire.Chunk{{Sha256: ref.Sha256, Offset: 1, Data: []byte("x")}, {Sha256: ref.Sha256, Data: []byte("long")}, {Sha256: ref.Sha256, Data: []byte("bad")}, {Sha256: returnDigest(nil), Data: []byte("x")}} {
		if in.WriteChunk(ctx, chunk) == nil {
			t.Fatal("invalid chunk accepted")
		}
	}
	t.Log("rejected gaps, excess length, corrupt digest and unrequested chunks")
	valid := &wire.Chunk{Sha256: ref.Sha256, Data: []byte("log")}
	checkReturn(t, in.WriteChunk(ctx, valid))
	rejectReturn(t, "duplicate delivery", in.WriteChunk(ctx, valid))
	_, err = in.Seal(ctx)
	rejectReturn(t, "truncated set", err)
	checkReturn(t, in.Close())
	view := &returnObserver{fence: fixture.Workspace.Plan.Fence, data: make(map[wire.Channel][]byte)}
	in = fixture.begin(t, view)
	checkReturn(
		t,
		in.Progress(
			ctx,
			view.fence,
			&wire.Progress{Channel: wire.Channel_CHANNEL_STDOUT, Redacted: []byte("protected-")},
		),
	)
	rejectReturn(
		t,
		"split inbound secret",
		in.Progress(
			ctx,
			view.fence,
			&wire.Progress{Channel: wire.Channel_CHANNEL_STDOUT, Offset: 10, Redacted: []byte("canary-value\n")},
		),
	)
	if len(view.data) != 0 {
		t.Fatal("presented unverified bytes")
	}
	checkNoLeak(t, fixture.caller)
}

type returnJournal struct {
	fleet.Journal
	history fleet.History
}

func (j *returnJournal) ReadFleetHistory(context.Context, string) (fleet.History, error) {
	return j.history, nil
}

func testReturnRollback(t *testing.T) {
	ctx := t.Context()
	fixture := returnCase(t, 64)
	fixture.file(t, reportPath, []byte("abcdef"))
	fixture.file(t, dumpPath, []byte("verified"))
	receipt, err := fixture.spool(t).Finish(ctx, fixture.Installed, fixture.Observation)
	checkReturn(t, err)
	in := fixture.begin(t, nil)
	checkReturn(t, in.Accept(ctx, receipt))
	ready, ref := receipt.Artifacts[0].Evidence, receipt.Artifacts[1].Evidence
	checkReturn(t, in.WriteChunk(ctx, &wire.Chunk{Sha256: ready.Sha256, Data: []byte("verified")}))
	checkReturn(t, in.WriteChunk(ctx, &wire.Chunk{Sha256: ref.Sha256, Data: []byte("abc")}))
	_, err = in.Seal(ctx)
	rejectReturn(t, "partial seal", err)
	store := NewResultStore(fixture.caller)
	fence := fixture.Workspace.Plan.Fence
	journal := &returnJournal{history: fleet.History{Request: &fleetv1.FleetRequest{RequestId: fence.RequestId}}}
	rejectReturn(t, "reclaim while publisher active", store.Reclaim(ctx, fence, journal))
	checkReturn(t, in.Close())
	fake := returnCommit(Staged{Fence: fence, Receipt: receipt, Evidence: []*fleetv1.FleetEvidence{ready, ref}})
	_, err = store.Open(ctx, fake, ready.ArtifactId)
	rejectReturn(t, "partial read even with claimed commit", err)
	other := proto.CloneOf(fence)
	other.AttemptId = "another-attempt"
	second, err := store.Begin(
		ctx,
		Plan{Fence: other, Manifest: fixture.Workspace.Plan.Manifest},
		fixture.Workspace.Policy,
		nil,
	)
	checkReturn(t, err)
	checkReturn(
		t,
		second.Progress(ctx, other, &wire.Progress{Channel: wire.Channel_CHANNEL_STDOUT, Redacted: []byte("safe\n")}),
	)
	checkReturn(t, second.Close())
	checkReturn(t, store.Reclaim(ctx, fence, journal))
	entries, err := os.ReadDir(filepath.Join(fixture.caller, returnDigest(protocolPayload(t, fence))))
	checkReturn(t, err)
	if len(entries) != 0 {
		t.Fatal("uncommitted files retained")
	}
	second, err = store.Begin(
		ctx,
		Plan{Fence: other, Manifest: fixture.Workspace.Plan.Manifest},
		fixture.Workspace.Policy,
		nil,
	)
	checkReturn(t, err)
	if second.Cursor().StdoutOffset != 5 {
		t.Fatal("unrelated attempt was reclaimed")
	}
	checkReturn(t, second.Close())
	t.Log("rollback uncommitted entries=0 other attempt retained redacted bytes=5")
}

func testReturnSubstitution(t *testing.T) {
	ctx := t.Context()
	fixture := returnCase(t, 100)
	fixture.file(t, reportPath, []byte("original"))
	fixture.file(t, dumpPath, []byte("log"))
	spool := fixture.spool(t)
	wrong := fixture.Observation
	wrong.Scope.Fence = proto.CloneOf(fixture.Scope.Fence)
	wrong.Scope.Fence.HolderId = "different"
	_, err := spool.Finish(ctx, fixture.Installed, wrong)
	rejectReturn(t, "different destination scope holder", err)
	writeGuarded(t, spool.Streams().Stdout, "progress\n")
	receipt, err := spool.Finish(ctx, fixture.Installed, fixture.Observation)
	checkReturn(t, err)
	wrong = fixture.Observation
	wrong.Result = proto.CloneOf(fixture.Result)
	wrong.Result.ExitStatus = proto.Int32(1)
	_, err = spool.Finish(ctx, fixture.Installed, wrong)
	rejectReturn(t, "changed status on repeated finish", err)
	fence := fixture.Workspace.Plan.Fence
	owner := returnDigest(protocolPayload(t, fence))
	view := &returnObserver{fence: fence, data: make(map[wire.Channel][]byte)}
	for _, attack := range []struct {
		name  string
		data  string
		index int
	}{
		{"inbound dump credential", canary, 0},
		{"inbound undeclared dump signature", "MDMPdata", 1},
		{"caller blob symlink", "ordinary", 1},
	} {
		fixture.caller = filepath.Join(t.TempDir(), "private")
		in := fixture.begin(t, nil)
		// A digest and size supplied by the peer match the forbidden bytes.
		bad := proto.CloneOf(receipt)
		ref := bad.Artifacts[attack.index].Evidence
		ref.SizeBytes = int64(len(attack.data))
		ref.Sha256 = returnDigest([]byte(attack.data))
		checkReturn(t, spool.Replay(ctx, nil, in))
		checkReturn(t, in.Accept(ctx, bad))
		outside := filepath.Join(t.TempDir(), "sentinel")
		checkReturn(t, os.WriteFile(outside, []byte("unchanged"), 0o600))
		if attack.name == "caller blob symlink" {
			checkReturn(t, os.Symlink(outside, filepath.Join(fixture.caller, owner, "blob-"+ref.Sha256)))
		}
		checkReturn(t, in.WriteChunk(ctx, &wire.Chunk{Sha256: ref.Sha256, Data: []byte(attack.data[:1])}))
		rejectReturn(
			t,
			attack.name,
			in.WriteChunk(ctx, &wire.Chunk{Sha256: ref.Sha256, Offset: 1, Data: []byte(attack.data[1:])}),
		)
		data, readErr := os.ReadFile(outside)
		checkReturn(t, readErr)
		if string(data) != "unchanged" {
			t.Fatal("wrote through caller symlink")
		}
		checkNoLeak(t, fixture.caller)
		checkReturn(t, in.Close())
	}
	checkReturn(t, os.WriteFile(filepath.Join(fixture.worker, owner, "stdout"), []byte("replaced\n"), 0o600))
	rejectReturn(t, "stream replacement before replay", spool.Replay(ctx, nil, view))
	if len(view.data) != 0 {
		t.Fatal("forwarded modified spool")
	}
}

func testMixedReturn(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []string{"local dump", "local dump copy", "denied dump"} {
		fixture := returnCase(t, 64)
		rules := fixture.Workspace.Plan.Manifest.Outputs
		rules.Dumps = wire.Delivery_DELIVERY_LOCAL
		if kind == "denied dump" {
			rules.Dumps = wire.Delivery_DELIVERY_DENY
		}
		rules.Outputs[1].Delivery = rules.Dumps
		fixture.bind(t)
		fixture.file(t, dumpPath, []byte("site-data"))
		report := "public"
		if kind == "local dump copy" {
			report += "site-data"
		}
		fixture.file(t, reportPath, []byte(report))
		spool := fixture.spool(t)
		writeGuarded(t, spool.Streams().Diagnostic, "site-data\n")
		receipt, err := spool.Finish(ctx, fixture.Installed, fixture.Observation)
		if kind != "local dump" {
			rejectReturn(t, kind, err)
			continue
		}
		checkReturn(t, err)
		if len(receipt.Artifacts) != 1 || receipt.Artifacts[0].Evidence.Sha256 != returnDigest([]byte(report)) ||
			receipt.Diagnostic.SizeBytes != 0 {
			t.Fatal("mixed output leaked local dump or lost report")
		}
		in := fixture.begin(t, nil)
		checkReturn(t, in.Accept(ctx, receipt))
		transferResults(t, spool, in, fixture.Workspace.Plan.Fence, receipt)
		t.Log("mixed policy public bytes=6 local dump and diagnostics bytes returned=0")
	}
}

func TestFleetR12_ProofWorkSources(t *testing.T) {
	t.Run("supervised-scope-and-sealed-report", proofSealedReport)
	for _, late := range []bool{false, true} {
		r := newControllerRig(t)
		original := proto.CloneOf(r.exec.Grant.Attempt)
		var received, verified, accepted, discarded, cleaned, interrupted int
		r.cfg.Work = WorkObserver{r.key.RequestID: func(event WorkEvent) {
			if event.Plan.Fence.AttemptId != r.key.AttemptID || !proto.Equal(event.Attempt, original) {
				t.Fatal("lost original custody")
			}
			switch {
			case event.LateDigest != "":
				if !validSHA256(event.LateDigest) {
					t.Fatal("unfenced discard")
				}
				discarded++
			case event.Verified:
				verified++
			case event.Receipt != nil:
				received++
			case event.Result != nil:
				accepted++
			case event.Cleanup != nil:
				cleaned++
			case event.Interrupted:
				interrupted++
			}
		}}
		r.restart()
		if late {
			r.beforeAppend = r.replaceAttempt
		}
		_, err := r.Execute(t.Context(), r.exec)
		if late {
			if err == nil || interrupted != 1 {
				t.Fatal("missing interrupted publication")
			}
			r.restart()
			_, err = r.Reconcile(t.Context(), r.key, nil)
		}
		r.check(err)
		if received < 1 || verified != 1 || cleaned != 1 || accepted+discarded != 1 || late != (discarded == 1) {
			t.Fatalf(
				"receipt=%d checked=%d accepted=%d late=%d cleanup=%d",
				received,
				verified,
				accepted,
				discarded,
				cleaned,
			)
		}
		t.Logf(
			"transport checked reports=%d accepted=%d late rejection=%d interrupted=%d cleanup=%d",
			verified,
			accepted,
			discarded,
			interrupted,
			cleaned,
		)
	}
}

func proofSealedReport(t *testing.T) {
	ctx := t.Context()
	fixture := returnCase(t, 1<<20)
	plan := fixture.Workspace.Plan
	plan.Manifest.Gate = &wire.Gate{Report: reportPath}
	fixture.bind(t)
	data := []byte(`{"Test":"TestOne","Action":"pass"}`)
	fixture.file(t, reportPath, data)
	clock := &controllerRig{}
	runtime := ScopeRuntime{clock: clock}
	record := scopeRecord{
		ID:          fixture.Scope.ID,
		Incarnation: fixture.Scope.Incarnation,
		Fence:       plan.Fence,
		Started:     clock.Now(),
	}
	group := processGroup{sample: func(sample *fleetv1.FleetReadings) (bool, error) {
		sample.CpuUsec = proto.Int64(15)
		return false, nil
	}}
	_, err := runtime.sample(&record, group)
	checkReturn(t, err)
	fixture.Readings = record.Readings
	record.Incarnation = "replacement"
	_, err = runtime.sample(&record, group)
	checkReturn(t, err)
	if !validSHA256(fixture.Readings.ProcessScopeId) ||
		record.Readings.ProcessScopeId == fixture.Readings.ProcessScopeId {
		t.Fatal("scope identity survived replacement")
	}
	spool := fixture.spool(t)
	receipt, err := spool.Finish(ctx, fixture.Installed, fixture.Observation)
	checkReturn(t, err)
	in := fixture.begin(t, nil)
	checkReturn(t, in.Accept(ctx, receipt))
	transferResults(t, spool, in, plan.Fence, receipt)
	var checked int
	observers := WorkObserver{plan.Fence.RequestId: func(event WorkEvent) {
		if !event.Verified || !bytes.Equal(event.Report, data) ||
			event.Receipt.Artifacts[0].Evidence.Sha256 != returnDigest(data) ||
			!proto.Equal(event.Receipt.Readings, fixture.Readings) ||
			event.Receipt.Readings.Actual.RamBytes != nil {
			t.Fatal("changed report, process or unknown dimension")
		}
		checked++
	}}
	session := exchange{JournalController: NewController(ControllerConfig{Work: observers}), Intent: Intent{Plan: plan}}
	checkReturn(t, session.recordStage(in, receipt))
	if checked != 1 {
		t.Fatal("missing checked report")
	}
	t.Logf(
		"supervised process scope preserved through verified report count=%d hash=%s, unknown RAM retained",
		checked,
		returnDigest(data),
	)
}
