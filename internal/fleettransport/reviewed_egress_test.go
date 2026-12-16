package fleettransport

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// reviewedSpoolCase is the reviewed isolation fixture with a manifest that
// names both approved outputs, so the production spool will accept it. The
// policy carries the approved binding, its independent permission and the
// redactions under test.
func reviewedSpoolCase(ctx context.Context, t *testing.T, redactions [][]byte) (isoCase, Workspace) {
	t.Helper()
	rc := isoFixture(ctx, t)
	manifest := rc.installed.Workspace.Plan.Manifest
	manifest.Pins.CodeRevision = &fleetv1.FleetRevision{Commit: "source"}
	manifest.Outputs = &wire.OutputPolicy{
		MaxBytes: proto.Int64(4096),
		Files:    returnFiles,
		Dumps:    denyFiles,
		Outputs: []*wire.Output{
			{Path: "out/result.json", Required: true, Delivery: returnFiles},
			{Path: "out/member.txt", Required: true, Delivery: returnFiles},
			{Path: "out/probe.txt", Required: true, Delivery: returnFiles},
		},
	}
	runtimeSeal(t, rc.installed.Workspace.Plan)
	rc.installed.Workspace.Policy = Policy{
		Redactions: redactions,
		Tool:       rc.installed.Workspace.Policy.Tool,
		Outputs: fleet.Outputs{
			MaxBytes: 4096,
			Paths:    []string{"out/result.json", "out/member.txt", "out/probe.txt"},
			Return:   fleet.DeliveryReturn,
			Dump:     fleet.DeliveryDeny,
		},
		Reviewed:           rc.binding,
		ReviewedPermission: rc.permission,
	}
	return rc, rc.installed.Workspace
}

// reviewedRun launches the approved reporter with the spool's own private
// sink as its stdout and its diagnostics stream as stderr, then waits for it.
func reviewedRun(ctx context.Context, t *testing.T, rc isoCase, spool Spool) (Scope, Observation) {
	t.Helper()
	streams := spool.Streams()
	scope, err := rc.runner.Reserve(ctx, rc.installed.Workspace.Plan.Fence)
	isoMust(t, err)
	isoMust(t, rc.runner.StartReviewed(
		ctx, scope, rc.installed, rc.env, Streams{Stderr: streams.Stderr},
		reviewedAttempt{Binding: rc.binding, Permission: rc.permission, Result: streams.Stdout},
	))
	obs, err := rc.runner.Wait(ctx, scope)
	isoMust(t, err)
	return scope, obs
}

// reviewedCollect reads one returned blob through the production Collect.
func reviewedCollect(
	ctx context.Context,
	t *testing.T,
	spool Spool,
	scope Scope,
	receipt *wire.Receipt,
	sha string,
) []byte {
	t.Helper()
	digest, err := ReceiptSHA256(scope.Fence, receipt)
	isoMust(t, err)
	var out bytes.Buffer
	err = spool.Collect(ctx, &wire.Collect{ReceiptSha256: digest, Sha256: sha}, func(c *wire.Chunk) error {
		out.Write(c.Data)
		return nil
	})
	isoMust(t, err)
	return out.Bytes()
}

// reviewedRoot is a private spool root, as the receipt store requires.
func reviewedRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	isoMust(t, os.Chmod(root, 0o700))
	return root
}

func readDirNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names, nil
}

func TestFleetR9_ReviewedEgress(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := t.Context()

	t.Run("valid-return-through-real-spool", func(t *testing.T) {
		rc, ws := reviewedSpoolCase(ctx, t, nil)
		root := reviewedRoot(t)
		spool, err := NewEgress().Open(ctx, ws, root)
		isoMust(t, err)
		scope, obs := reviewedRun(ctx, t, rc, spool)
		receipt, err := spool.Finish(ctx, rc.installed, obs)
		isoMust(t, err)
		if len(receipt.Artifacts) != 3 {
			t.Fatalf("returned artifacts: %v", receipt.Artifacts)
		}
		if receipt.Stdout.GetSizeBytes() != 0 {
			t.Fatalf("reporter stdout reached the public stream: %v", receipt.Stdout)
		}
		byPath := map[string]*wire.Artifact{}
		for _, artifact := range receipt.Artifacts {
			byPath[artifact.Output.GetPath()] = artifact
		}
		result := byPath["out/result.json"]
		if result == nil ||
			string(reviewedCollect(ctx, t, spool, scope, receipt, result.Evidence.Sha256)) != isoRecipeAt {
			t.Fatalf("returned result is not the sealed reporter output")
		}
		member := byPath["out/member.txt"]
		if member == nil ||
			string(reviewedCollect(ctx, t, spool, scope, receipt, member.Evidence.Sha256)) != "member-bytes" {
			t.Fatalf("returned member is not the sealed reporter output")
		}
		isoMust(t, spool.Close())

		reopened, err := NewEgress().Open(ctx, ws, root)
		isoMust(t, err)
		again, err := reopened.Finish(ctx, rc.installed, obs)
		isoMust(t, err)
		if !proto.Equal(again, receipt) {
			t.Fatal("reopened spool sealed a different receipt")
		}
		if string(reviewedCollect(ctx, t, reopened, scope, again, result.Evidence.Sha256)) != isoRecipeAt {
			t.Fatal("reopened spool does not return the sealed result")
		}
		isoMust(t, reopened.Close())
	})

	t.Run("secret-output-refused-on-finish", func(t *testing.T) {
		rc, ws := reviewedSpoolCase(ctx, t, [][]byte{[]byte("member-bytes")})
		spool, err := NewEgress().Open(ctx, ws, reviewedRoot(t))
		isoMust(t, err)
		defer spool.Close()
		_, obs := reviewedRun(ctx, t, rc, spool)
		if receipt, err := spool.Finish(ctx, rc.installed, obs); err == nil {
			t.Fatalf("secret-bearing output was returned: %v", receipt)
		}
	})

	t.Run("secret-output-refused-on-reopen", func(t *testing.T) {
		rc, ws := reviewedSpoolCase(ctx, t, nil)
		root := reviewedRoot(t)
		spool, err := NewEgress().Open(ctx, ws, root)
		isoMust(t, err)
		_, obs := reviewedRun(ctx, t, rc, spool)
		_, err = spool.Finish(ctx, rc.installed, obs)
		isoMust(t, err)
		isoMust(t, spool.Close())

		// The same sealed attempt, now reopened under a policy that names a
		// secret inside a returned output: the reopen must refuse it.
		ws.Policy.Redactions = [][]byte{[]byte("member-bytes")}
		if reopened, err := NewEgress().Open(ctx, ws, root); err == nil {
			isoMust(t, reopened.Close())
			t.Fatal("reopened spool returned a secret-bearing output")
		}
	})

	t.Run("symlinked-result-refused-on-reopen", func(t *testing.T) {
		rc, ws := reviewedSpoolCase(ctx, t, nil)
		root := reviewedRoot(t)
		spool, err := NewEgress().Open(ctx, ws, root)
		isoMust(t, err)
		_, obs := reviewedRun(ctx, t, rc, spool)
		_, err = spool.Finish(ctx, rc.installed, obs)
		isoMust(t, err)
		isoMust(t, spool.Close())

		names, err := readDirNames(root)
		isoMust(t, err)
		if len(names) != 1 {
			t.Fatalf("sealed attempt storage: %v", names)
		}
		dir := filepath.Join(root, names[0])
		sink := filepath.Join(dir, reviewedSinkFile)
		if _, err := reopenReviewed(rc.installed, rc.binding, dir, nil); err != nil {
			t.Fatalf("untampered sealed sink refused: %v", err)
		}
		data, err := os.ReadFile(sink)
		isoMust(t, err)
		outside := filepath.Join(t.TempDir(), "result")
		isoMust(t, os.WriteFile(outside, data, 0o600))
		isoMust(t, os.Remove(sink))
		isoMust(t, os.Symlink(outside, sink))
		if files, err := reopenReviewed(rc.installed, rc.binding, dir, nil); err == nil {
			t.Fatalf("reopen followed a symlinked result out of its sink: %v", files)
		}
	})

	t.Run("unsealable-attempt-refused-on-finish", func(t *testing.T) {
		rc, ws := reviewedSpoolCase(ctx, t, nil)
		root := reviewedRoot(t)
		spool, err := NewEgress().Open(ctx, ws, root)
		isoMust(t, err)
		defer spool.Close()
		_, obs := reviewedRun(ctx, t, rc, spool)
		names, err := readDirNames(root)
		isoMust(t, err)
		if len(names) != 1 {
			t.Fatalf("attempt storage: %v", names)
		}
		// A directory where the seal's temporary file belongs keeps the seal
		// from being written, so Finish must refuse rather than return a receipt.
		isoMust(t, os.Mkdir(filepath.Join(root, names[0], reviewedSealFile+".tmp"), 0o700))
		if receipt, err := spool.Finish(ctx, rc.installed, obs); err == nil {
			t.Fatalf("attempt returned a receipt with no seal on disk: %v", receipt)
		}
	})

	t.Run("sealed-attempt-not-sealed-again", func(t *testing.T) {
		rc, ws := reviewedSpoolCase(ctx, t, nil)
		spool, err := NewEgress().Open(ctx, ws, reviewedRoot(t))
		isoMust(t, err)
		defer spool.Close()
		_, obs := reviewedRun(ctx, t, rc, spool)
		_, err = spool.Finish(ctx, rc.installed, obs)
		isoMust(t, err)
		// The seal is on disk now; sealing the same sink again must fail, and
		// the failure must reach the caller rather than returning the outputs.
		guarded, ok := spool.(*guardedSpool)
		if !ok {
			t.Fatalf("spool is %T, not the guarded spool", spool)
		}
		if files, err := finishReviewed(rc.installed, rc.binding, guarded.reviewed.sink, nil); err == nil {
			t.Fatalf("sealed attempt was sealed again: %v", files)
		}
	})

	t.Run("unauthorized-attempt-refused-before-disk", func(t *testing.T) {
		cases := map[string]func(*testing.T, *isoCase, *Workspace){
			"no-permission": func(_ *testing.T, _ *isoCase, ws *Workspace) {
				ws.Policy.ReviewedPermission = nil
			},
			"permission-for-other-proof": func(_ *testing.T, rc *isoCase, ws *Workspace) {
				p := *rc.permission
				p.Proof++
				ws.Policy.ReviewedPermission = &p
			},
			"binding-without-manifest-descriptor": func(_ *testing.T, _ *isoCase, ws *Workspace) {
				ws.Plan.Manifest = proto.CloneOf(ws.Plan.Manifest)
				ws.Plan.Manifest.Reviewed = nil
			},
			"ordinary-policy-with-reviewed-manifest": func(_ *testing.T, _ *isoCase, ws *Workspace) {
				ws.Policy.Reviewed = nil
				ws.Policy.ReviewedPermission = nil
			},
			"attempt-substituted": func(_ *testing.T, _ *isoCase, ws *Workspace) {
				ws.Plan.Fence = proto.CloneOf(ws.Plan.Fence)
				ws.Plan.Fence.AttemptId = "attempt-other"
			},
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				rc, ws := reviewedSpoolCase(ctx, t, nil)
				mutate(t, &rc, &ws)
				root := reviewedRoot(t)
				if spool, err := NewEgress().Open(ctx, ws, root); err == nil {
					isoMust(t, spool.Close())
					t.Fatal("unauthorized reviewed attempt opened a spool")
				}
				entries, err := readDirNames(root)
				isoMust(t, err)
				if len(entries) != 0 {
					t.Fatalf("refused attempt left storage: %v", entries)
				}
			})
		}
	})
}
