package publication

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// packaged retains content outside any repository and returns the target that publishes it.
func (p *project) packaged(t *testing.T, content string) Target {
	t.Helper()
	path := filepath.Join(p.root, "package")
	write(t, path, content, 0o600)
	return Target{Package: path, Digest: digestOf(content), Destination: filepath.Join(p.installed, "list")}
}

// TestVerifiedBytesArePublished: a retained package is installed by digest, without a repository.
func TestVerifiedBytesArePublished(t *testing.T) {
	p := newProject(t)
	target := p.packaged(t, listOne)
	got, err := target.Install(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digestOf(listOne), Confirmed: true, Changed: true})
	wantInstalled(t, p, listOne)
	got, err = target.Inspect(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digestOf(listOne), Confirmed: true})
}

// TestAnotherPackageIsRefused: bytes that are not the accepted ones never reach the destination.
func TestAnotherPackageIsRefused(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, p *project, target *Target){
		"changed bytes":  func(t *testing.T, _ *project, target *Target) { t.Helper(); write(t, target.Package, listTwo, 0o600) },
		"no digest":      func(_ *testing.T, _ *project, target *Target) { target.Digest = "" },
		"a short digest": func(_ *testing.T, _ *project, target *Target) { target.Digest = "sha256:12" },
		"both sources":   func(_ *testing.T, p *project, target *Target) { target.Repository = p.repo },
		"missing":        func(_ *testing.T, _ *project, target *Target) { target.Package += "-gone" },
		"a relative path": func(_ *testing.T, _ *project, target *Target) {
			target.Package = "package"
		},
		"a symlink": func(t *testing.T, _ *project, target *Target) {
			t.Helper()
			if err := os.Symlink(target.Package, target.Package+"-link"); err != nil {
				t.Fatal(err)
			}
			target.Package += "-link"
		},
		"another tracked program": func(_ *testing.T, p *project, target *Target) {
			*target = p.target(p.one)
			target.Digest = digestOf(listTwo)
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			target := p.packaged(t, listOne)
			change(t, p, &target)
			got, err := target.Install(t.Context())
			if err == nil || errors.Is(err, ErrUncertain) || got.Confirmed {
				t.Fatalf("got receipt %+v, error %v; want a certain refusal", got, err)
			}
			wantInstalled(t, p, "")
		})
	}
}

// TestReplaceNeedsTheExpectedContent: only what was approved for replacement is replaced, and nothing is left behind.
func TestReplaceNeedsTheExpectedContent(t *testing.T) {
	for name, tc := range map[string]struct {
		holds, expect string
		is            error
	}{
		"as expected":         {listOne, digestOf(listOne), nil},
		"absent as expected":  {"", Absent, nil},
		"another program":     {"mine\n", digestOf(listOne), ErrChanged},
		"absent unexpectedly": {"", digestOf(listOne), ErrChanged},
		"present unexpectedly": {
			listOne, Absent, ErrChanged,
		},
		"no expectation": {listOne, "", ErrChanged},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			target := p.packaged(t, listTwo)
			if tc.holds != "" {
				write(t, target.Destination, tc.holds, 0o700)
			}
			asked := 0
			got, err := target.Replace(t.Context(), Guard{Expect: tc.expect, Before: func(context.Context) error {
				asked++
				wantHolds(t, p.installed, tc.holds)
				return nil
			}})
			if tc.is != nil {
				if !errors.Is(err, tc.is) || got.Confirmed || asked != 0 {
					t.Fatalf("got receipt %+v, error %v, asked %d times; want %v", got, err, asked, tc.is)
				}
				wantInstalled(t, p, tc.holds)
				return
			}
			wantReceipt(t, got, err, Receipt{Digest: digestOf(listTwo), Confirmed: true, Changed: true})
			if asked != 1 {
				t.Fatalf("asked %d times, want once", asked)
			}
			got, err = target.Replace(t.Context(), Guard{Expect: tc.expect, Before: func(context.Context) error {
				t.Error("asked about content that is already in place")
				return nil
			}})
			wantReceipt(t, got, err, Receipt{Digest: digestOf(listTwo), Confirmed: true})
		})
	}
}

// TestTheLastAnswerDecides: a refusal, an ended context or a changed destination after the answer prevents the write.
func TestTheLastAnswerDecides(t *testing.T) {
	refused := errors.New("grant withdrawn")
	for name, tc := range map[string]struct {
		before func(t *testing.T, cancel context.CancelFunc, destination string) error
		is     error
		holds  string
	}{
		"refused": {func(*testing.T, context.CancelFunc, string) error { return refused }, refused, listOne},
		"ended": {func(_ *testing.T, cancel context.CancelFunc, _ string) error {
			cancel()
			return nil
		}, context.Canceled, listOne},
		"changed": {func(t *testing.T, _ context.CancelFunc, destination string) error {
			t.Helper()
			write(t, destination, "mine\n", 0o700)
			return nil
		}, ErrChanged, "mine\n"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			target := p.packaged(t, listTwo)
			write(t, target.Destination, listOne, 0o700)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			got, err := target.Replace(ctx, Guard{Expect: digestOf(listOne), Before: func(context.Context) error {
				return tc.before(t, cancel, target.Destination)
			}})
			if !errors.Is(err, tc.is) || errors.Is(err, ErrUncertain) || got.Confirmed || got.Changed {
				t.Fatalf("got receipt %+v, error %v; want %v and no write", got, err, tc.is)
			}
			wantInstalled(t, p, tc.holds)
		})
	}
}

// TestAClaimKeepsPublicationsOut: a claimed directory is neither written nor reported on.
func TestAClaimKeepsPublicationsOut(t *testing.T) {
	p := newProject(t)
	target := p.packaged(t, listTwo)
	lease, err := Claim(target.Destination)
	if err != nil {
		t.Fatal(err)
	}
	if held, lookErr := lease.Look(); lookErr != nil || held != (Held{Digest: Absent}) {
		t.Fatalf("Look = %+v, %v; want nothing there", held, lookErr)
	}
	if _, err = target.Replace(t.Context(), Guard{Expect: Absent}); !errors.Is(err, ErrBusy) {
		t.Fatalf("Replace = %v, want ErrBusy", err)
	}
	if _, err = Look(target.Destination); !errors.Is(err, ErrBusy) {
		t.Fatalf("Look = %v, want ErrBusy", err)
	}
	lease.Release()
	write(t, target.Destination, listOne, 0o600)
	held, err := Look(target.Destination)
	if err != nil || held != (Held{Digest: digestOf(listOne)}) {
		t.Fatalf("Look = %+v, %v; want %s, not runnable", held, err, digestOf(listOne))
	}
	if err = os.Chmod(target.Destination, 0o700); err != nil {
		t.Fatal(err)
	}
	if held, err = Look(target.Destination); err != nil || !held.Runnable {
		t.Fatalf("Look = %+v, %v; want it runnable", held, err)
	}
}

// TestAMissingDirectoryIsOffline tells a destination that is away from one that refuses.
func TestAMissingDirectoryIsOffline(t *testing.T) {
	p := newProject(t)
	target := p.packaged(t, listTwo)
	target.Destination = filepath.Join(p.root, "away", "list")
	if _, err := target.Replace(t.Context(), Guard{Expect: Absent}); !errors.Is(err, ErrOffline) {
		t.Fatalf("Replace = %v, want ErrOffline", err)
	}
	if _, err := Look(target.Destination); !errors.Is(err, ErrOffline) {
		t.Fatalf("Look = %v, want ErrOffline", err)
	}
}

// TestStoreKeepsOneVerifiedCopy: content is obtained once, and only content with its digest is kept.
func TestStoreKeepsOneVerifiedCopy(t *testing.T) {
	p := newProject(t)
	store := Store{Dir: p.installed}
	fills := 0
	fill := func(content string) func(context.Context, io.Writer) error {
		return func(_ context.Context, out io.Writer) error {
			fills++
			_, err := io.WriteString(out, content)
			return err
		}
	}
	digest := digestOf(listOne)
	if err := store.Keep(t.Context(), digest, fill(listTwo)); err == nil || !strings.Contains(err.Error(), digest) {
		t.Fatalf("Keep = %v, want the wrong content refused", err)
	}
	if _, err := os.Stat(store.Package(digest)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused package was kept: %v", err)
	}
	for range 2 {
		if err := store.Keep(t.Context(), digest, fill(listOne)); err != nil {
			t.Fatal(err)
		}
	}
	if fills != 2 {
		t.Fatalf("obtained content %d times, want one refused and one kept", fills)
	}
	target := Target{Package: store.Package(digest), Digest: digest, Destination: filepath.Join(p.root, "kept")}
	got, err := target.Install(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digest, Confirmed: true, Changed: true})

	if err = os.Remove(store.Package(digest)); err != nil {
		t.Fatal(err)
	}
	write(t, store.Package(digest), "damaged\n", 0o600)
	if err = store.Keep(t.Context(), digest, fill(listOne)); err != nil || fills != 3 {
		t.Fatalf("Keep = %v after %d fills, want the damaged copy replaced", err, fills)
	}
	if err = store.Keep(t.Context(), "../escape", fill(listOne)); err == nil || fills != 3 {
		t.Fatalf("Keep = %v, want the name refused", err)
	}
}

// TestStoreKeepsDigestsApart: a copy under way for one digest does not hold up another digest, while the same digest
// is still refused until its copy is complete.
func TestStoreKeepsDigestsApart(t *testing.T) {
	p := newProject(t)
	store := Store{Dir: p.installed}
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- store.Keep(t.Context(), digestOf(listOne), func(_ context.Context, out io.Writer) error {
			close(started)
			<-release
			_, err := io.WriteString(out, listOne)
			return err
		})
	}()
	<-started
	if err := store.Keep(t.Context(), digestOf(listTwo), func(_ context.Context, out io.Writer) error {
		_, err := io.WriteString(out, listTwo)
		return err
	}); err != nil {
		t.Fatalf("Keep of another digest = %v, want it kept while the first is under way", err)
	}
	if err := store.Keep(t.Context(), digestOf(listOne), func(context.Context, io.Writer) error {
		t.Fatal("the same digest was obtained twice")
		return nil
	}); !errors.Is(err, ErrBusy) {
		t.Fatalf("Keep of the same digest = %v, want ErrBusy", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for digest, content := range map[string]string{digestOf(listOne): listOne, digestOf(listTwo): listTwo} {
		if data, err := os.ReadFile(store.Package(digest)); err != nil || string(data) != content {
			t.Fatalf("package %s = %q, %v, want its content", digest, data, err)
		}
	}
}
