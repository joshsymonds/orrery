package fleettransport

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestFleetR9_ReviewedSpool covers the durable private sink: the result is
// fsynced and sealed with every output digest in Finish, a reopen verifies the
// seal without any launch, and nothing unsealed, tampered or oversize is returned.
func TestFleetR9_ReviewedSpool(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := t.Context()

	t.Run("sealed-result-reopens-without-relaunch", func(t *testing.T) {
		rc := isoFixture(ctx, t)
		dir := isoPrivateDir(t)
		sink, err := openReviewedSink(dir, 256)
		if err != nil {
			t.Fatal(err)
		}
		scope, err := rc.runner.Reserve(ctx, rc.installed.Workspace.Plan.Fence)
		if err != nil {
			t.Fatal(err)
		}
		if err = rc.runner.StartReviewed(
			ctx, scope, rc.installed, rc.env, Streams{Stderr: &bytes.Buffer{}}, rc.attempt(sink),
		); err != nil {
			t.Fatal(err)
		}
		if _, err = rc.runner.Wait(ctx, scope); err != nil {
			t.Fatal(err)
		}
		finished, err := finishReviewed(rc.installed, rc.binding, sink, isoPolicySecrets())
		if err != nil {
			t.Fatal(err)
		}
		if err = sink.Close(); err != nil {
			t.Fatal(err)
		}
		groups := len(rc.manager.groups)
		reopened, err := reopenReviewed(rc.installed, rc.binding, dir, isoPolicySecrets())
		if err != nil {
			t.Fatal(err)
		}
		if len(rc.manager.groups) != groups {
			t.Fatal("reopen relaunched a process")
		}
		if string(reopened["out/result.json"]) != isoRecipeAt || string(reopened["out/member.txt"]) != "member-bytes" ||
			string(reopened["out/probe.txt"]) != "reviewed" {
			t.Fatalf("reopened outputs: %q", reopened)
		}
		if len(finished) != len(reopened) {
			t.Fatalf("reopened output set differs: %v %v", finished, reopened)
		}
	})

	t.Run("unsealed-sink-refused", func(t *testing.T) {
		rc := isoFixture(ctx, t)
		dir := isoPrivateDir(t)
		sink, err := openReviewedSink(dir, 256)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = sink.Write([]byte(isoRecipe)); err != nil {
			t.Fatal(err)
		}
		if err = sink.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err = reopenReviewed(rc.installed, rc.binding, dir, isoPolicySecrets()); err == nil {
			t.Fatal("unsealed result was returned")
		}
	})

	t.Run("tampered-result-or-member-refused", func(t *testing.T) {
		mutations := map[string]func(t *testing.T, rc isoCase, dir string){
			"result-bytes-changed": func(t *testing.T, _ isoCase, dir string) {
				t.Helper()
				isoMust(t, os.WriteFile(filepath.Join(dir, reviewedSinkFile), []byte("tampered-result!!!!"), 0o600))
			},
			"member-bytes-changed": func(t *testing.T, rc isoCase, _ string) {
				t.Helper()
				isoMust(
					t,
					os.WriteFile(filepath.Join(rc.installed.Reports, "members", "a"), []byte("member-BYTES"), 0o600),
				)
			},
			"seal-removed": func(t *testing.T, _ isoCase, dir string) {
				t.Helper()
				isoMust(t, os.Remove(filepath.Join(dir, reviewedSealFile)))
			},
		}
		for name, mutate := range mutations {
			t.Run(name, func(t *testing.T) {
				rc := isoFixture(ctx, t)
				dir, sink := isoFinishedSink(ctx, t, rc)
				isoMust(t, sink.Close())
				mutate(t, rc, dir)
				if _, err := reopenReviewed(rc.installed, rc.binding, dir, isoPolicySecrets()); err == nil {
					t.Fatal("tampered sealed output was returned")
				}
			})
		}
	})

	t.Run("sink-refuses-leftover-or-loose-storage", func(t *testing.T) {
		dir := isoPrivateDir(t)
		isoMust(t, os.WriteFile(filepath.Join(dir, reviewedSinkFile), []byte("leftover"), 0o600))
		if _, err := openReviewedSink(dir, 256); err == nil {
			t.Fatal("leftover result reused as this attempt's sink")
		}
		loose := filepath.Join(t.TempDir(), "loose")
		isoMust(t, os.Mkdir(loose, 0o755))
		if _, err := openReviewedSink(loose, 256); err == nil {
			t.Fatal("sink opened in a directory that is not private")
		}
		link := filepath.Join(t.TempDir(), "link")
		isoMust(t, os.Symlink(t.TempDir(), link))
		if _, err := openReviewedSink(link, 256); err == nil {
			t.Fatal("sink opened through a symlink")
		}
	})

	t.Run("oversize-write-refused-and-kept-out", func(t *testing.T) {
		sink, err := openReviewedSink(isoPrivateDir(t), 4)
		if err != nil {
			t.Fatal(err)
		}
		defer sink.Close()
		if _, err = sink.Write([]byte("12345")); err == nil {
			t.Fatal("oversize result accepted")
		}
		if got, _ := sink.result(); len(got) != 0 {
			t.Fatalf("refused bytes were kept: %q", got)
		}
	})
}

// isoFinishedSink runs the approved reporter into a durable sink and seals it.
func isoFinishedSink(ctx context.Context, t *testing.T, rc isoCase) (string, *reviewedSink) {
	t.Helper()
	dir := isoPrivateDir(t)
	sink, err := openReviewedSink(dir, 256)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := rc.runner.Reserve(ctx, rc.installed.Workspace.Plan.Fence)
	if err != nil {
		t.Fatal(err)
	}
	if err = rc.runner.StartReviewed(
		ctx, scope, rc.installed, rc.env, Streams{Stderr: &bytes.Buffer{}}, rc.attempt(sink),
	); err != nil {
		t.Fatal(err)
	}
	if _, err = rc.runner.Wait(ctx, scope); err != nil {
		t.Fatal(err)
	}
	if _, err = finishReviewed(rc.installed, rc.binding, sink, isoPolicySecrets()); err != nil {
		t.Fatal(err)
	}
	return dir, sink
}
