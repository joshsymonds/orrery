package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// Keep the accepted identity and all expected witnesses together with the
// original evidence. Matching identifies observations only, never truth.
func (b *batch) claim(ctx context.Context, index int, claim Claim) {
	current := b.start("accepted-claim", "accepted-claim")
	current.record("claim", claim)
	if len(claim.Argv) == 0 || current.runClaim(ctx, index, claim) {
		current.Outputs = append(current.Outputs, claim.Evidence...)
		current.Reason = "claim witnesses recorded for review"
		if claim.Structured != nil && claim.Phase != "red" && !claim.Structured.SolutionReport(current.stdout) {
			current.stop(missing, "required tests or literal not established by this command")
		}
		for _, witness := range claim.Witnesses {
			state := claimWitness(claim, witness, current.stdout)
			if state != observed {
				if current.State == observed {
					current.stop(state, "required witnesses")
				}
				current.Reason += " " + witness + " " + state.String()
			}
		}
	}
	if current.shared != "" {
		current.Reason += " (measured by " + current.shared + ")"
	}
	agreement := claim.Agreement
	current.Reason = fmt.Sprintf(
		"%s v%d plan %d %s %s: %s",
		agreement.Contract,
		agreement.Version,
		agreement.Plan,
		claim.Requirement,
		claim.Phase,
		current.Reason,
	)
	b.add(current)
}

func claimWitness(claim Claim, witness, stdout string) v1.ProofRecord_Outcome {
	if len(claim.Argv) > 0 {
		return commandWitness(stdout, witness, true)
	}
	state := missing
	for _, out := range claim.Evidence {
		if out.Name != witness {
			continue
		}
		if out.Integrity == v1.ProofRecord_OUTCOME_UNSPECIFIED {
			return unavailableState
		}
		if out.Integrity != observed {
			return out.Integrity
		}
		state = observed
	}
	return state
}

func commandWitness(stdout, witness string, literal bool) v1.ProofRecord_Outcome {
	state := missing
	for line := range strings.SplitSeq(stdout, "\n") {
		line = strings.TrimSpace(line)
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[0] == "---" && fields[2] == witness {
			switch fields[1] {
			case "SKIP:":
				return skipped
			case "FAIL:":
				return failed
			case "PASS:":
				state = observed
			}
		}
		if literal && line == witness {
			state = observed
		}
	}
	return state
}

const deliveryEnv = "ORRERY_DELIVERY_"

func (s *step) runClaim(ctx context.Context, index int, claim Claim) bool {
	const privateDir = 0700
	if len(claim.Artifacts) == 0 {
		return s.measureClaim(ctx, claim)
	}
	dir := fmt.Sprintf("claims/%d", index)
	if err := s.artifacts.MkdirAll("claims", privateDir); err != nil {
		s.err = errors.Join(s.err, err)
		return false
	}
	if err := s.artifacts.Mkdir(dir, privateDir); err != nil {
		s.err = errors.Join(s.err, err)
		return false
	}
	root, err := s.artifacts.OpenRoot(dir)
	if err != nil {
		s.err = errors.Join(s.err, err)
		return false
	}
	env := []string{"ORRERY_ARTIFACTS=" + filepath.Join(s.req.Artifacts, dir)}
	ok := s.invokeClaim(ctx, env, claim.Argv)
	s.collect(root, dir, claim.Artifacts)
	s.err = errors.Join(s.err, root.Close())
	return ok && s.State == observed
}

// measurement is one command's result within a batch, which fixes the checkout,
// environment and overlay. runs holds the receipt each task has credited to it.
type measurement struct {
	argv          []string
	phase, stdout string
	reason        string
	state         v1.ProofRecord_Outcome
	outputs       []*v1.ProofRecord_Output
	runs          map[string]string
}

// serves reports whether claim asks for this measurement. Two receipts of one
// task are independent samples, so each keeps a command of its own.
func (m *measurement) serves(claim Claim) bool {
	run, credited := m.runs[claim.Task]
	return m.phase == claim.Phase && slices.Equal(m.argv, claim.Argv) && (!credited || run == claim.Run)
}

// Identical commands share one execution, including its failure. Each claim
// still records its identity and matches its own witnesses. A claim with named
// files never gets here, because its command writes to a private directory.
func (s *step) measureClaim(ctx context.Context, claim Claim) bool {
	at := slices.IndexFunc(s.measured, func(m *measurement) bool { return m.serves(claim) })
	if at < 0 {
		first := len(s.Outputs)
		ok := s.invokeClaim(ctx, nil, claim.Argv)
		s.measured = append(s.measured, &measurement{
			argv:    claim.Argv,
			phase:   claim.Phase,
			stdout:  s.stdout,
			reason:  s.Reason,
			state:   s.State,
			outputs: slices.Clone(s.Outputs[first:]),
			runs:    map[string]string{claim.Task: claim.Run},
		})
		return ok
	}
	m := s.measured[at]
	m.runs[claim.Task] = claim.Run
	s.stdout = m.stdout
	s.stop(m.state, m.reason)
	s.Outputs = append(s.Outputs, m.outputs...)
	if len(m.outputs) > 0 {
		s.shared = m.outputs[0].Name
	}
	return m.state == observed
}

// Only accesses during this command count. Inventory and other claims
// cannot establish that this invocation consumed an external input.
func (s *step) invokeClaim(ctx context.Context, env, argv []string) bool {
	watches := map[string]int{}
	defer func() {
		for _, fd := range watches {
			s.err = errors.Join(s.err, unix.Close(fd))
		}
	}()
	for i, member := range s.req.Delivery {
		if member.Repository == s.req.Pin.Repository || !s.req.commandClaims() {
			continue
		}
		dir := s.req.peerDir(i)
		fd, err := watchPeer(dir)
		if err != nil {
			s.err = errors.Join(s.err, err)
			return false
		}
		watches[member.Change] = fd
		env = append(env, fmt.Sprintf("%s%d=%s", deliveryEnv, i, dir))
	}
	ok := s.invoke(ctx, env, argv...)
	for name, fd := range watches {
		var event [unix.SizeofInotifyEvent]byte
		n, err := unix.Read(fd, event[:])
		if err != nil || n != len(event) || binary.NativeEndian.Uint32(event[4:8])&unix.IN_ACCESS == 0 {
			s.err = errors.Join(s.err, fmt.Errorf("no measured read of %q", name), err)
		}
	}
	return ok
}

func watchPeer(dir string) (int, error) {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return -1, fmt.Errorf("watch peer: %w", err)
	}
	err = filepath.WalkDir(dir, func(name string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		if _, watchErr := unix.InotifyAddWatch(fd, name, unix.IN_ACCESS|unix.IN_ONESHOT); watchErr != nil {
			return fmt.Errorf("watch peer file: %w", watchErr)
		}
		return nil
	})
	if err != nil {
		return -1, errors.Join(err, unix.Close(fd))
	}
	return fd, nil
}
