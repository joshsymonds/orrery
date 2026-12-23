package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

const (
	privateFile      = 0600
	observed         = v1.ProofRecord_OUTCOME_SUCCEEDED
	failed           = v1.ProofRecord_OUTCOME_FAILED
	missing          = v1.ProofRecord_OUTCOME_MISSING
	skipped          = v1.ProofRecord_OUTCOME_SKIPPED
	unavailableState = v1.ProofRecord_OUTCOME_UNAVAILABLE
)

type batch struct {
	artifacts *os.Root
	req       Request
	root      *os.Root
	exec      Execute
	obs       *v1.ProofRecord_Observation
	steps     map[string]*step
	measured  []*measurement
	serial    int
	noExit    bool
	err       error
}

type step struct {
	*batch
	*v1.ProofRecord_Member
	stdout string
	// shared names the first output of the earlier claim's command that measured this one.
	shared string
}

type invocation struct {
	Argv  []string `json:"argv"`
	Env   []string `json:"env,omitempty"`
	Exit  *int32   `json:"exitCode"`
	Error string   `json:"error,omitempty"`
}

func (s *step) stop(state v1.ProofRecord_Outcome, reason string) {
	s.State, s.Reason = state, reason
}

func (s *step) save(kind, media string, data []byte) {
	s.serial++
	name := fmt.Sprintf("%06d-%s", s.serial, kind)
	if err := s.artifacts.WriteFile(name, data, privateFile); err != nil {
		s.err = errors.Join(s.err, err)
		return
	}
	size := int64(len(data))
	out := &v1.ProofRecord_Output{
		Run:       s.req.AttemptID,
		Name:      name,
		Kind:      kind,
		MediaType: media,
		Size:      &size,
		Sha256:    fmt.Sprintf("%x", sha256.Sum256(data)),
		Integrity: observed,
	}
	s.Outputs = append(s.Outputs, out)
	s.obs.Outputs = append(s.obs.Outputs, out)
}

func (s *step) record(kind string, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		s.err = errors.Join(s.err, err)
		return
	}
	s.save(kind, "application/json", data)
}

func (s *step) run(ctx context.Context, argv ...string) bool {
	return s.invoke(ctx, nil, argv...)
}

func (s *step) invoke(ctx context.Context, env []string, argv ...string) bool {
	var stdout, stderr bytes.Buffer
	call := invocation{Argv: argv, Env: env}
	err := ctx.Err()
	if err == nil {
		err = s.exec(ctx, Command{Argv: argv, Env: env, Stdout: &stdout, Stderr: &stderr})
	}
	s.stdout = stdout.String()
	s.save("stdout", "application/octet-stream", stdout.Bytes())
	s.save("stderr", "application/octet-stream", stderr.Bytes())
	var status interface{ ExitCode() int }
	exit := -1
	if errors.As(err, &status) {
		exit = status.ExitCode()
	}
	switch {
	case err == nil:
		call.Exit = new(int32)
	case exit >= 0 && exit <= math.MaxInt32:
		code := int32(exit)
		call.Exit = &code
		s.stop(failed, err.Error())
	default:
		s.stop(unavailableState, err.Error())
		s.noExit = true
	}
	if err != nil {
		call.Error = err.Error()
	}
	s.record("command", call)
	if !s.noExit && (s.obs.ExitCode == nil || *s.obs.ExitCode == 0) {
		s.obs.ExitCode = call.Exit
	}
	if s.noExit {
		s.obs.ExitCode = nil
	}
	return err == nil
}

func (b *batch) add(current *step) {
	obs := b.obs
	if len(obs.Members) == 0 {
		obs.Integrity = current.State
	} else if obs.Integrity != current.State {
		obs.Integrity = v1.ProofRecord_OUTCOME_MIXED
	}
	obs.Members = append(obs.Members, current.ProofRecord_Member)
	obs.Coverage.Members = append(obs.Coverage.Members, current.Name)
	if current.State != observed {
		obs.Coverage.Gaps = append(obs.Coverage.Gaps, current.Name+": "+current.Reason)
	}
}

func (b *batch) start(name, witness string) *step {
	return &step{
		batch: b,
		ProofRecord_Member: &v1.ProofRecord_Member{
			Name:    name,
			Witness: witness,
			State:   observed,
			Reason:  "command completed",
		},
	}
}
