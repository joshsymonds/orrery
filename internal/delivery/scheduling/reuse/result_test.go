package reuse_test

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/reuse"
)

func reader() reuse.Reader { return reuse.Reader{Consumer: "a", Principal: "engineer"} }

func withOutputs(consumer string, outputs ...reuse.Output) reuse.Request {
	r := request(consumer)
	r.Inputs.Outputs = outputs
	return r
}

func TestUnsuccessfulResultsReachTheirSubscribersOnly(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(*reuse.Result)
		want   reuse.Outcome
	}{
		"failed":            {func(r *reuse.Result) { r.Outcome, r.Evidence.ExitCode = reuse.Failed, 1 }, reuse.Failed},
		"stopped":           {func(r *reuse.Result) { r.Outcome = reuse.Stopped }, reuse.Stopped},
		"uncertain":         {func(r *reuse.Result) { r.Outcome = reuse.Uncertain }, reuse.Uncertain},
		"truncated":         {func(r *reuse.Result) { r.Evidence.Truncated = true }, reuse.Passed},
		"doubtful":          {func(r *reuse.Result) { r.Evidence.Limitation = "unmanaged process on host" }, reuse.Passed},
		"other inputs":      {func(r *reuse.Result) { r.Realized.Closure = digest("drifted") }, reuse.Uncertain},
		"unverified inputs": {func(r *reuse.Result) { r.Realized = reuse.Inputs{} }, reuse.Uncertain},
		"unknown realized":  {func(r *reuse.Result) { r.Realized.Unknown = []string{"x"} }, reuse.Uncertain},
		"no end":            {func(r *reuse.Result) { r.Evidence.Ended = time.Time{} }, reuse.Passed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			launch := f.claim(request("a"))
			f.claim(request("b"))
			result := f.passed(launch, inputs())
			c.change(&result)
			equal(t, c.want, f.complete(result))
			for _, consumer := range []string{"a", "b"} {
				r := f.receipt(consumer)
				equal(t, c.want, r.Outcome)
				present(t, r.Withheld)
			}
			equal(t, reuse.Run, f.claim(request("c")).Kind)
		})
	}
}

func TestMissingRequiredOutputIsNotASuccess(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := withOutputs("a", reuse.Output{Path: "bin/tool"}, reuse.Output{Path: "extra", Optional: true})
	d := f.claim(r)
	equal(t, reuse.Incomplete, f.complete(f.passed(d, r.Inputs, "extra", "x")))
	contains(t, f.receipt("a").Withheld, "bin/tool")
	r.Consumer, r.Attempt = "b", "attempt-b"
	d = f.claim(r)
	equal(t, reuse.Run, d.Kind)
	equal(
		t,
		reuse.Passed,
		f.complete(f.passed(d, r.Inputs, "bin/tool", "x")),
		"an optional output may be absent",
	)
}

func TestCompleteVerifiesContentAndIdentity(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := withOutputs("a", reuse.Output{Path: "out"})
	d := f.claim(r)
	good := func() reuse.Result { return f.passed(d, r.Inputs, "out", "content") }
	unreadable := errors.New("spool unavailable")
	for name, change := range map[string]func(*reuse.Result){
		"digest":       func(x *reuse.Result) { x.Artifacts[0].Digest = digest("other") },
		"digest form":  func(x *reuse.Result) { x.Artifacts[0].Digest = "../../etc/passwd" },
		"longer":       func(x *reuse.Result) { x.Artifacts[0].Size-- },
		"shorter":      func(x *reuse.Result) { x.Artifacts[0].Size++ },
		"negative":     func(x *reuse.Result) { x.Artifacts[0].Size = -1 },
		"undeclared":   func(x *reuse.Result) { x.Artifacts = append(x.Artifacts, upload("surprise", "x")) },
		"duplicate":    func(x *reuse.Result) { x.Artifacts = append(x.Artifacts, x.Artifacts[0]) },
		"no content":   func(x *reuse.Result) { x.Artifacts[0].Open = nil },
		"exit code":    func(x *reuse.Result) { x.Evidence.ExitCode = 2 },
		"outcome":      func(x *reuse.Result) { x.Outcome = "fine" },
		"no outcome":   func(x *reuse.Result) { x.Outcome = "" },
		"store's own":  func(x *reuse.Result) { x.Outcome = reuse.Incomplete },
		"output limit": func(x *reuse.Result) { x.Evidence.Text = strings.Repeat("x", 1<<16) },
	} {
		result := good()
		change(&result)
		_, err := f.store.Complete(t.Context(), result)
		isErr(t, err, reuse.ErrInvalid, name)
	}
	result := good()
	result.Artifacts[0].Open = func() (io.ReadCloser, error) { return nil, unreadable }
	_, err := f.store.Complete(t.Context(), result)
	isErr(t, err, unreadable)
	result = good()
	result.Attempt = "nothing"
	_, err = f.store.Complete(t.Context(), result)
	isErr(t, err, reuse.ErrUnknown)
	f.refuses("a", reuse.ErrPending)
	empty(t, f.files("content"), "a refused receipt leaves nothing behind")
	f.complete(good())
}

func TestCompletionIsRecordedOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	d := f.claim(request("a"))
	result := f.passed(d, inputs())
	f.complete(result)
	f.restart()
	f.advance(time.Minute)
	equal(t, reuse.Passed, f.complete(result), "a replayed receipt")
	changed := result
	changed.Evidence.Text = "another account"
	_, err := f.store.Complete(t.Context(), changed)
	isErr(t, err, reuse.ErrStale)
	equal(t, "ok "+d.Attempt, f.receipt("a").Evidence.Text)
	yes(t, f.receipt("a").Recorded.Before(f.clock()))
}

func TestReceiptSurvivesRestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := withOutputs("a", reuse.Output{Path: "out"})
	d := f.claim(r)
	f.restart()
	equal(t, []string{"a"}, f.live()[0].Consumers)
	again := f.claim(r)
	yes(t, again.Replayed)
	equal(t, d.Attempt, again.Attempt)
	f.complete(f.passed(d, r.Inputs, "out", "content"))
	before := f.receipt("a")
	f.restart()
	equal(t, before, f.receipt("a"))
	r.Consumer, r.Attempt = "b", "attempt-b"
	equal(t, reuse.Hit, f.claim(r).Kind)
}

func TestAccessIsRecheckedAtDelivery(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(withOutputs("a", reuse.Output{Path: "out"}), "out", "private output")
	equal(t, reuse.Passed, f.receipt("a").Outcome)
	f.policy.set(func(p *policy) { p.denied["engineer"] = true })
	f.refuses("a", reuse.ErrDenied)
	target := filepath.Join(t.TempDir(), "out")
	r, err := f.store.Materialize(t.Context(), reader(), target)
	isErr(t, err, reuse.ErrDenied)
	empty(t, r)
	absent(t, target)

	successor, err := f.store.Receipt(t.Context(), reuse.Reader{Consumer: "a", Principal: "successor"})
	isNil(t, err, "access belongs to the reader, not to whoever claimed")
	equal(t, "a", successor.Consumer)
	last := f.policy.reads[len(f.policy.reads)-1]
	equal(t, reuse.Access{
		Principal: "successor", Consumer: "a", Attempt: "attempt-a", Origin: "engineer", Boundary: "orrery",
	}, last)
}

func TestRevocationDuringMaterializationLeavesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(withOutputs("a", reuse.Output{Path: "out"}), "out", "private output")
	parent := t.TempDir()
	f.policy.set(func(p *policy) {
		p.authorize = func(reuse.Access) {
			staged, err := filepath.Glob(filepath.Join(parent, "*", "out"))
			isNil(t, err)
			if len(staged) != 0 {
				count(t, staged, 1)
				data, err := os.ReadFile(staged[0])
				isNil(t, err)
				equal(t, "private output", string(data))
				p.set(func(p *policy) { p.denied["engineer"] = true })
			}
		}
	})
	_, err := f.store.Materialize(t.Context(), reader(), filepath.Join(parent, "out"))
	isErr(t, err, reuse.ErrDenied)
	left, err := os.ReadDir(parent)
	isNil(t, err)
	empty(t, left)
}

func TestMaterializeWritesVerifiedFiles(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := withOutputs("a", reuse.Output{Path: "bin/tool"}, reuse.Output{Path: "report.txt"})
	d := f.claim(r)
	result := f.passed(d, r.Inputs, "bin/tool", "#!/bin/sh\n", "report.txt", "fine")
	result.Artifacts[0].Executable = true
	f.complete(result)
	target := filepath.Join(t.TempDir(), "out")
	got, err := f.store.Materialize(t.Context(), reader(), target)
	isNil(t, err)
	equal(t, f.receipt("a"), got)
	for path, want := range map[string]struct {
		content string
		mode    os.FileMode
	}{"bin/tool": {"#!/bin/sh\n", 0o700}, "report.txt": {"fine", 0o600}} {
		full := filepath.Join(target, path)
		content, readErr := os.ReadFile(full)
		isNil(t, readErr)
		equal(t, want.content, string(content))
		info, statErr := os.Stat(full)
		isNil(t, statErr)
		equal(t, want.mode, info.Mode())
	}
	overwrite(t, filepath.Join(target, "report.txt"), "edited by the consumer")
	other := filepath.Join(t.TempDir(), "again")
	_, err = f.store.Materialize(t.Context(), reader(), other)
	isNil(t, err, "a consumer's copy is its own")
	_, err = f.store.Materialize(t.Context(), reader(), target)
	isErr(t, err, os.ErrExist)
	content, err := os.ReadFile(filepath.Join(target, "report.txt"))
	isNil(t, err)
	equal(t, "edited by the consumer", string(content))
}

func TestUnsafeOutputPathsAreRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, path := range []string{"", ".", "..", "../up", "/etc/passwd", "a/../../b", "a//b", "a/", "nul\x00", "\xff"} {
		r := withOutputs("a", reuse.Output{Path: path})
		_, err := f.store.Claim(t.Context(), r)
		isErr(t, err, reuse.ErrInvalid, "%q", path)
	}
	for _, paths := range [][]string{{"x", "x"}, {"x", "x/y"}} {
		_, err := f.store.Claim(
			t.Context(),
			withOutputs("a", reuse.Output{Path: paths[0]}, reuse.Output{Path: paths[1]}),
		)
		isErr(t, err, reuse.ErrInvalid, "%q cannot both exist", paths)
	}
}

func TestDamagedContentIsAMissAndIsNeverDelivered(t *testing.T) {
	t.Parallel()
	for name, damage := range map[string]func(*testing.T, string){
		"changed": func(t *testing.T, path string) { t.Helper(); overwrite(t, path, "forged!") },
		"longer":  func(t *testing.T, path string) { t.Helper(); overwrite(t, path, "content and more") },
		"missing": func(t *testing.T, path string) { t.Helper(); isNil(t, os.Remove(path)) },
		"link": func(t *testing.T, path string) {
			t.Helper()
			elsewhere := filepath.Join(t.TempDir(), "elsewhere")
			isNil(t, os.WriteFile(elsewhere, []byte("content"), 0o600))
			isNil(t, os.Remove(path))
			isNil(t, os.Symlink(elsewhere, path))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			r := withOutputs("a", reuse.Output{Path: "out"})
			f.finished(r, "out", "content")
			damage(t, filepath.Join(f.dir, "content", strings.TrimPrefix(digest("content"), "sha256:")))
			target := filepath.Join(t.TempDir(), "out")
			_, err := f.store.Materialize(t.Context(), reader(), target)
			isErr(t, err, reuse.ErrDamaged)
			absent(t, target)

			r.Consumer, r.Attempt = "b", "attempt-b"
			d := f.claim(r)
			equal(t, reuse.Run, d.Kind)
			f.complete(f.passed(d, r.Inputs, "out", "content"))
			_, err = f.store.Materialize(t.Context(), reuse.Reader{Consumer: "b", Principal: "engineer"}, target)
			isNil(t, err, "a new execution replaces the damaged copy")
			r.Consumer, r.Attempt = "c", "attempt-c"
			equal(t, reuse.Hit, f.claim(r).Kind)
		})
	}
}

func TestDamagedEvidenceTextIsNotDelivered(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	d := f.finished(request("a"))
	overwrite(t, filepath.Join(f.dir, "content", strings.TrimPrefix(digest("ok "+d.Attempt), "sha256:")), "all is well")
	f.refuses("a", reuse.ErrDamaged)
	equal(t, reuse.Run, f.claim(request("b")).Kind)
}

func TestDamagedRecordIsNeitherServedNorRelaunched(t *testing.T) {
	t.Parallel()
	for name, damage := range map[string]func(string) string{
		"outcome": func(s string) string { return strings.Replace(s, `"passed"`, `"failed"`, 1) },
		"cut":     func(s string) string { return s[:len(s)/2] },
		"format": func(s string) string {
			var envelope map[string]json.RawMessage
			isNil(t, json.Unmarshal([]byte(s), &envelope))
			envelope["format"] = json.RawMessage("-1")
			data, err := json.Marshal(envelope)
			isNil(t, err)
			return string(data)
		},
		"empty": func(string) string { return "" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.finished(request("a"))
			records := f.files("attempts")
			count(t, records, 1)
			before, err := os.ReadFile(records[0])
			isNil(t, err)
			after := damage(string(before))
			differ(t, string(before), after)
			isNil(t, f.store.Close())
			overwrite(t, records[0], after)
			f.open()
			equal(t, []string{filepath.Base(records[0])}, f.store.Damaged())
			f.refuses("a", reuse.ErrUnknown)
			_, err = f.store.Claim(t.Context(), request("a"))
			isErr(t, err, reuse.ErrDamaged, "its physical ID may already have run")
			equal(t, reuse.Run, f.claim(request("b")).Kind)
		})
	}
}

func TestStoreHoldsNoCommandOrBindingAndStaysPrivate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := request("a")
	r.Inputs.Command = []string{"deploy", "--token=hunter2"}
	r.Inputs.Bindings = map[string]string{"SECRET_NAME": "version-9"}
	f.finished(r)
	isNil(t, filepath.WalkDir(f.dir, func(path string, entry os.DirEntry, err error) error {
		isNil(t, err)
		info, err := entry.Info()
		isNil(t, err)
		empty(t, info.Mode().Perm()&0o077, path)
		if entry.IsDir() {
			return nil
		}
		content, err := os.ReadFile(path)
		isNil(t, err)
		for _, private := range []string{"hunter2", "SECRET_NAME", "version-9"} {
			no(t, strings.Contains(string(content), private), private)
		}
		return nil
	}))
}

func TestOneProcessHoldsTheStore(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, err := reuse.Open(f.dir, f.policy, f.options)
	isErr(t, err, reuse.ErrBusy)
}

func TestReceiptFollowsDeclaredOutputOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := withOutputs("a", reuse.Output{Path: "z"}, reuse.Output{Path: "a"})
	f.finished(r, "z", "first", "a", "second")
	f.restart()
	got := f.receipt("a")
	count(t, got.Artifacts, 2)
	equal(t, "z", got.Artifacts[0].Path)
	equal(t, "a", got.Artifacts[1].Path)
}
