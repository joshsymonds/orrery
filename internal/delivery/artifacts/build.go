package artifacts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// deliver runs the project's command and then, only if it succeeded, leaves its output under a name outside the
// checkout. The rename is last, so a file with that name is complete.
const deliver = `sh -ec "$1"
test -f "$2"
cp -- "$2" "$3.partial"
mv -- "$3.partial" "$3"`

// decide starts the next build of a Record. The ID follows from the Record, so every process that reads the same
// decision submits the same command.
func (s *Service) decide(rec *Record) {
	now := s.now()
	b := Build{
		ID:      "build-" + rec.Key + "-" + strconv.Itoa(len(rec.Builds)+1),
		Decided: now.UnixMilli(),
		Phase:   Building,
	}
	if rec.TimeoutMillis > 0 {
		b.Deadline = b.Decided + rec.TimeoutMillis
	}
	rec.Phase, rec.Reason = Building, ""
	rec.Builds = append(rec.Builds, b)
}

func (s *Service) staged(id string) string { return filepath.Join(s.Staging, id) }

// build submits the decided command once, or collects its result.
func (s *Service) build(ctx context.Context, rec Record) (Record, error) {
	b := rec.Builds[len(rec.Builds)-1]
	seen, err := s.Commands.Inspect(ctx, b.ID)
	if err != nil {
		return rec, fmt.Errorf("artifacts: inspect build: %w", err)
	}
	switch seen.State {
	case CommandUnknown:
		if b.Submitted {
			return s.settle(ctx, rec, b, seen, Uncertain, nil, "the command service lost a build it had confirmed")
		}
		return s.submit(ctx, rec, b)
	case CommandRunning:
		return s.confirm(ctx, rec, b)
	case CommandExited:
		return s.collect(ctx, rec, b, seen)
	case CommandLost:
		return s.settle(ctx, rec, b, seen, Uncertain, nil, "the end of the build was not seen: "+seen.Detail)
	default:
		return rec, fmt.Errorf("artifacts: unknown command state %q", seen.State)
	}
}

func (s *Service) submit(ctx context.Context, rec Record, b Build) (Record, error) {
	if b.Deadline != 0 && s.now().UnixMilli() >= b.Deadline {
		return s.settle(ctx, rec, b, Outcome{}, Failed, nil, "the deadline passed before the build was submitted")
	}
	err := s.Commands.Submit(ctx, Command{
		ID: b.ID, Repository: rec.Repository, Revision: rec.Input.Revision,
		Environment: rec.Input.Environment, Platform: rec.Input.Platform, Deadline: b.Deadline,
		Argv: []string{"sh", "-ec", deliver, "artifact-build", rec.Input.Build, rec.Input.Output, s.staged(b.ID)},
	})
	if err != nil {
		return rec, fmt.Errorf("artifacts: submit build: %w", err)
	}
	return s.confirm(ctx, rec, b)
}

// confirm records that the command service holds the build, so that forgetting it later is not taken for never having
// run it.
func (s *Service) confirm(ctx context.Context, rec Record, b Build) (Record, error) {
	if b.Submitted {
		return rec, nil
	}
	return s.change(ctx, rec.Key, func(now *Record) error {
		if current := now.running(b.ID); current != nil {
			current.Submitted = true
		}
		return nil
	})
}

// running returns the build named id while the Record still waits for it.
func (r *Record) running(id string) *Build {
	if n := len(r.Builds); r.Phase == Building && n > 0 && r.Builds[n-1].ID == id {
		return &r.Builds[n-1]
	}
	return nil
}

// collect checks a finished build against everything that was pinned and takes its output into the holdings.
func (s *Service) collect(ctx context.Context, rec Record, b Build, seen Outcome) (Record, error) {
	if seen.ExitCode != 0 {
		phase := Failed
		if seen.ExitCode < 0 {
			phase = Uncertain
		}
		return s.settle(
			ctx,
			rec,
			b,
			seen,
			phase,
			nil,
			fmt.Sprintf("the build ended with exit %d: %s", seen.ExitCode, seen.Detail),
		)
	}
	for _, pin := range []struct{ name, got, want string }{
		{"revision", seen.Revision, rec.Input.Revision},
		{"platform", seen.Platform, rec.Input.Platform},
		{"environment", seen.Environment, rec.Input.Environment},
	} {
		if pin.got != pin.want {
			return s.settle(ctx, rec, b, seen, Failed, nil,
				fmt.Sprintf("the build ran on %s %q, not %q", pin.name, pin.got, pin.want))
		}
	}
	blob, err := s.take(ctx, b.ID)
	if errors.Is(err, ErrMissing) || errors.Is(err, ErrMismatch) {
		return s.settle(ctx, rec, b, seen, Failed, nil, "the build's output: "+err.Error())
	}
	if err != nil {
		return rec, err
	}
	if rec.Artifact != nil && rec.Artifact.Blob != blob {
		return s.settle(ctx, rec, b, seen, Failed, nil,
			fmt.Sprintf("the build made %s, not the accepted %s", blob.Digest, rec.Artifact.Digest))
	}
	made := &Artifact{Input: rec.Input, Blob: blob, Tree: seen.Tree}
	if rec.Artifact != nil {
		made.Evidence = append(made.Evidence, rec.Artifact.Evidence...)
	}
	if seen.Evidence != "" {
		made.Evidence = append(made.Evidence, seen.Evidence)
	}
	return s.settle(ctx, rec, b, seen, Ready, made, "")
}

// take copies a build's output into the holdings and identifies it.
func (s *Service) take(ctx context.Context, id string) (Blob, error) {
	file, err := openRegular(s.staged(id))
	if err != nil {
		return Blob{}, err
	}
	blob, err := identify(ctx, file)
	if err == nil {
		err = s.Holdings.Receive(ctx, blob, file)
	}
	return blob, errors.Join(err, closed(file))
}

// settle records how a build ended and then removes its output, which the holdings have by now if it was good. A
// Record that no longer waits for this build is left as it is.
func (s *Service) settle(
	ctx context.Context, rec Record, b Build, seen Outcome, phase Phase, made *Artifact, reason string,
) (Record, error) {
	reason = brief(reason)
	rec, err := s.change(ctx, rec.Key, func(now *Record) error {
		current := now.running(b.ID)
		if current == nil {
			return nil
		}
		current.Phase, current.Evidence, current.Reason = phase, seen.Evidence, reason
		current.Ended = s.now().UnixMilli()
		now.Phase, now.Reason = phase, reason
		if made != nil {
			now.Artifact = made
		}
		return nil
	})
	if err != nil {
		return rec, err
	}
	return rec, s.clear(rec)
}

// clear removes the staged output of each build that ended. An uncertain one may still be writing, and what it left is
// evidence.
func (s *Service) clear(rec Record) error {
	for _, b := range rec.Builds {
		if b.Phase != Ready && b.Phase != Failed {
			continue
		}
		for _, name := range []string{s.staged(b.ID), s.staged(b.ID) + ".partial"} {
			if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("artifacts: remove staged output: %w", err)
			}
		}
	}
	return nil
}

// brief keeps the start of a reason, which names the cause. The evidence has the whole output.
func brief(reason string) string {
	const limit = 400
	if text := []rune(reason); len(text) > limit {
		return string(text[:limit]) + "…"
	}
	return reason
}
