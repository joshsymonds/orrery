package delivery

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/artifacts"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	artifactOrigin = "artifact"
	// noBuild explains itself when storage lacks a package that nothing can make.
	noBuild = "echo 'the policy defines no build' >&2; exit 1"
)

// supplies connects the artifact package to durable records. Builds run as
// attempts of s, whose gate the caller holds.
type supplies struct {
	c *Controller
	s *state
	k *v1.Candidate
}

func (u *supplies) row(ctx context.Context, key string) (*v1.ArtifactRecord, int64, error) {
	row, found, err := u.c.db.Delivery(ctx, artifactPrefix+key)
	if err != nil {
		return nil, 0, fmt.Errorf("read artifact record: %w", err)
	}
	record := &v1.DeliveryRecord{}
	if found {
		if err = proto.Unmarshal(row.Data, record); err != nil {
			return nil, 0, fmt.Errorf("decode artifact record: %w", err)
		}
	}
	if record.Artifact == nil {
		record.Artifact = &v1.ArtifactRecord{}
	}
	return record.Artifact, row.Version, nil
}

func (u *supplies) edit(ctx context.Context, key string, change func(*v1.ArtifactRecord) error) error {
	gate := u.c.gate(artifactPrefix + key)
	gate.Lock()
	defer gate.Unlock()
	record, version, err := u.row(ctx, key)
	if err != nil {
		return err
	}
	before := proto.CloneOf(record)
	if failure := change(record); failure != nil {
		return failure
	}
	if version > 0 && proto.Equal(before, record) {
		return nil
	}
	data, err := proto.Marshal(&v1.DeliveryRecord{Artifact: record})
	if err != nil {
		return fmt.Errorf("encode artifact record: %w", err)
	}
	next := store.DeliveryRecord{ID: artifactPrefix + key, Version: version + 1, Data: data}
	if err = u.c.db.SaveDeliveryVersion(ctx, next, nil, nil); err != nil {
		return fmt.Errorf("commit artifact record: %w", err)
	}
	return nil
}

// Update serializes one artifact across Designs on its own row.
func (u *supplies) Update(ctx context.Context, key string, change func(*artifacts.Record) error) error {
	return u.edit(ctx, key, func(row *v1.ArtifactRecord) error {
		record := new(artifacts.Record)
		if len(row.State) > 0 {
			if err := json.Unmarshal(row.State, record); err != nil {
				return fmt.Errorf("decode artifact state: %w", err)
			}
		}
		if err := change(record); err != nil {
			return err
		}
		data, err := json.Marshal(record)
		if err != nil {
			return fmt.Errorf("encode artifact state: %w", err)
		}
		row.State = data
		return nil
	})
}

// Submit runs a build once. The record that first asked for it keeps it.
func (u *supplies) Submit(ctx context.Context, command artifacts.Command) error {
	if command.Platform != platform() {
		return fmt.Errorf("this host builds for %s, not %s", platform(), command.Platform)
	}
	if u.s.attempt(command.ID) != nil {
		return nil
	}
	if err := u.claim(ctx, command.ID); err != nil {
		return err
	}
	now := u.c.now().UnixMilli()
	u.s.Attempts = append(u.s.Attempts, &v1.CommandAttempt{
		Id: command.ID, Actor: controllerActor, Agreement: u.s.Generation, Host: u.c.host, Submitted: now,
		Deadline: command.Deadline, Subject: subject(candidateKind, u.k.Submission.Id), Origin: artifactOrigin,
		Status: status(pending, "queued", command.ID, now),
		Manifest: &v1.InputManifest{
			Revision: command.Revision, Directory: ".", Environment: command.Environment, Argv: command.Argv,
		},
	})
	return u.c.save(ctx, u.s)
}

// buildKey is the artifact that a build ID names.
func buildKey(id string) string {
	key := strings.TrimPrefix(id, "build-")
	return key[:max(strings.LastIndexByte(key, '-'), 0)]
}

// claim makes one record responsible for one build of an artifact. Another
// takes over when that record closed, and for any later build.
func (u *supplies) claim(ctx context.Context, id string) error {
	return u.edit(ctx, buildKey(id), func(row *v1.ArtifactRecord) error {
		if row.Host != "" && row.Host != u.s.id && row.Build == id {
			other, err := u.c.snapshot(ctx, row.Host)
			if err != nil {
				return err
			}
			if !other.closed() {
				return &rollout.RefusalError{Reason: row.Host + " is starting the build that both need"}
			}
		}
		row.Host, row.Build = u.s.id, id
		return nil
	})
}

// Inspect finds a build in the record that runs it.
func (u *supplies) Inspect(ctx context.Context, id string) (artifacts.Outcome, error) {
	s := u.s
	a := s.attempt(id)
	if a == nil {
		row, _, err := u.row(ctx, buildKey(id))
		if err != nil {
			return artifacts.Outcome{}, err
		}
		if row.Host != "" && row.Host != s.id {
			if s, err = u.c.snapshot(ctx, row.Host); err != nil {
				return artifacts.Outcome{}, err
			}
			a = s.attempt(id)
		}
	}
	if a == nil {
		return artifacts.Outcome{State: artifacts.CommandUnknown}, nil
	}
	if a.Ended == 0 {
		return artifacts.Outcome{State: artifacts.CommandRunning}, nil
	}
	out := artifacts.Outcome{
		State: artifacts.CommandLost, Revision: a.Manifest.GetRevision(), Tree: a.Manifest.GetTree(),
		Environment: a.Manifest.GetEnvironment(), Platform: a.Manifest.GetPlatform(), Evidence: a.Observation,
	}
	for _, o := range s.Observations {
		if o.Id != a.Observation {
			continue
		}
		out.ExitCode, out.Detail = o.GetExitCode(), cmp.Or(o.Evidence.GetText(), o.Evidence.GetLimitations())
		if o.GetExitCode() >= 0 {
			out.State = artifacts.CommandExited
		}
	}
	return out, nil
}

func platform() string { return runtime.GOOS + "/" + runtime.GOARCH }

func (c *Controller) supply(s *state, k *v1.Candidate, trusted string) (*artifacts.Service, error) {
	held, staged := filepath.Join(c.root, "artifacts"), filepath.Join(c.root, "builds")
	for _, dir := range []string{held, staged} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("prepare artifact storage: %w", err)
		}
	}
	holdings, err := artifacts.NewDirectory(held)
	if err != nil {
		return nil, fmt.Errorf("open artifact storage: %w", err)
	}
	use := &supplies{c: c, s: s, k: k}
	config := artifacts.Config{
		Ledger: use, Commands: use, Holdings: holdings, Staging: staged, Clock: c.intervals,
		Turns: &c.artifacts,
	}
	if trusted != "" {
		source, sourceErr := artifacts.NewDirectory(trusted)
		if sourceErr != nil {
			return nil, fmt.Errorf("open trusted storage: %w", sourceErr)
		}
		config.Source = source
	}
	service, err := artifacts.New(config)
	return service, errors.Join(err)
}

func artifactInput(s *state, k *v1.Candidate, p *artifactPolicy) artifacts.Input {
	return artifacts.Input{
		Revision: k.Revision, Configuration: cmp.Or(p.Configuration, "package"), Build: cmp.Or(p.Build, noBuild),
		Output: cmp.Or(p.Output, s.agreement().Artifact), Environment: s.Environment.GetVersion(), Platform: platform(),
	}
}

// produced obtains an executable Git does not track. The explanation is not
// empty when only a decision can bring one.
func (c *Controller) produced(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	policy *shippingPolicy,
) (*rollout.Artifact, string, error) {
	p, named := policy.Artifact, k.Submission.Package
	if p == nil || p.Build == "" && named == nil {
		return nil, "no accepted executable: " + s.agreement().Artifact +
			" is not tracked at the revision and the policy defines no build", nil
	}
	service, err := c.supply(s, k, p.Trusted)
	if err != nil {
		return nil, err.Error(), nil //nolint:nilerr // The Release records why it waits.
	}
	record, err := c.obtain(ctx, service, s, r, k, p)
	if errors.Is(err, errNotEstablished) {
		return nil, err.Error(), nil
	}
	if err != nil {
		return nil, "", err
	}
	if p.Build != "" {
		r.Builds = uint32(len(record.Builds)) //nolint:gosec // The count of recorded builds is small.
	}
	switch record.Phase {
	case artifacts.Ready:
		return &rollout.Artifact{Digest: record.Artifact.Digest, Key: record.Key}, "", nil
	case artifacts.Failed, artifacts.Uncertain:
		return nil, "the executable is " + string(record.Phase) + ": " + record.Reason, nil
	default:
		return nil, "", nil
	}
}

var errNotEstablished = errors.New("the executable is not established")

// obtain asks for the executable once for each batch. A failure then stands
// until somebody decides, and no later look repeats the build or the retrieval.
func (c *Controller) obtain(
	ctx context.Context,
	service *artifacts.Service,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	p *artifactPolicy,
) (artifacts.Record, error) {
	request := artifactRequest(s, r, k, p)
	key, err := request.Input.Key()
	if err != nil {
		return artifacts.Record{}, fmt.Errorf("%w: %w", errNotEstablished, err)
	}
	record, err := service.Advance(ctx, key)
	asked := slices.ContainsFunc(record.Consumers, func(one artifacts.Consumer) bool { return one.ID == r.Batch })
	if errors.Is(err, artifacts.ErrStale) || err == nil && !asked {
		if _, err = service.Request(ctx, request); err != nil {
			return record, fmt.Errorf("%w: %w", errNotEstablished, err)
		}
		record, err = service.Advance(ctx, key)
	}
	if err != nil {
		return record, fmt.Errorf("prepare the executable: %w", err)
	}
	return record, nil
}

func artifactRequest(s *state, r *v1.Release, k *v1.Candidate, p *artifactPolicy) artifacts.Request {
	in, named := artifactInput(s, k, p), k.Submission.Package
	request := artifacts.Request{
		Consumer: r.Batch, Repository: s.agreement().Repository, Input: in,
		Acceptance: artifacts.Acceptance{Candidate: k.Submission.Id, Revision: k.Revision, Evidence: k.Checks},
		Timeout:    time.Duration(p.TimeoutSeconds) * time.Second,
	}
	if named != nil {
		request.Artifact = &artifacts.Artifact{
			Input: in, Blob: artifacts.Blob{Digest: named.Digest, Size: named.Size}, Evidence: k.Checks,
		}
	}
	return request
}

// retrieve copies the bytes that a plan froze out of the controller's
// holdings. What the policy says now about later builds has no part in it.
func (c *Controller) retrieve(ctx context.Context, s *state, k *v1.Candidate, digest string, out io.Writer) error {
	recorded, err := s.rollout(k.Submission.Id)
	if err != nil {
		return err
	}
	// A policy that nobody can read now only leaves out the trusted storage.
	trusted := ""
	if _, policy, problem := c.laneOf(ctx, s); problem == nil && policy != nil && policy.Artifact != nil {
		trusted = policy.Artifact.Trusted
	}
	service, err := c.supply(s, k, trusted)
	if err != nil {
		return err
	}
	file, err := service.Open(ctx, recorded.Plan.Artifact.Key, digest)
	if err != nil {
		return fmt.Errorf("open the executable: %w", err)
	}
	defer file.Close()
	if _, err = io.Copy(out, file); err != nil {
		return fmt.Errorf("copy the executable: %w", err)
	}
	return nil
}

// rebuild permits one more build after a failed or uncertain one, or one more
// look in trusted storage for a named package.
func (c *Controller) rebuild(ctx context.Context, s *state, r *v1.Release, k *v1.Candidate) error {
	_, policy, err := c.laneOf(ctx, s)
	if err != nil || policy == nil || policy.Artifact == nil {
		return stale("the policy defines no executable to prepare again")
	}
	service, err := c.supply(s, k, policy.Artifact.Trusted)
	if err != nil {
		return err
	}
	named := k.Submission.Package != nil
	if named {
		if _, err = service.Request(ctx, artifactRequest(s, r, k, policy.Artifact)); err != nil {
			return stale(err.Error())
		}
	}
	key, err := artifactInput(s, k, policy.Artifact).Key()
	if err != nil {
		return fmt.Errorf("identify the executable: %w", err)
	}
	record, err := service.Advance(ctx, key)
	if err != nil {
		return fmt.Errorf("read the build: %w", err)
	}
	r.Waiting, r.Blocked = "", false
	if named && (record.Phase != artifacts.Failed || len(record.Builds) == 0) {
		return nil
	}
	// Storage still lacks a named package, or there never was one.
	last := ""
	if n := len(record.Builds); n > 0 {
		last = record.Builds[n-1].ID
	}
	if _, err = service.Retry(ctx, key, last); err != nil {
		return stale(err.Error())
	}
	return nil
}
