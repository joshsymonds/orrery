package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// sealedCommand is an operator's audit of a literal invocation, never read
// from a project, signal, MCP argument or the environment of the client.
type sealedCommand struct {
	Host      string   `json:"host"`
	Directory string   `json:"directory"`
	Argv      []string `json:"argv"`
	Effects   string   `json:"effects"`
}

const sealedCommandsEnv = "ORRERY_SEALED_COMMANDS"

var storeObject = regexp.MustCompile("^/nix/store/[0-9abcdfghijklmnpqrsvwxyz]{32}-[A-Za-z0-9+._?=-]+$")

func storeTool(name string) bool {
	return path.Clean(name) == name && storeObject.MatchString(path.Dir(path.Dir(name))) &&
		path.Base(path.Dir(name)) == "bin"
}

// Only an audited tool invoked with empty environment and immutable
// working tree qualifies. A mutable project launcher cannot be skipped.
func (d sealedCommand) matches(run store.CommandRun) bool {
	a := d.Argv
	return d.Effects == "pure-streams-v1" && d.Host == run.Host && d.Directory == run.Dir &&
		len(a) >= 5 && slices.Equal(a, run.Argv) && slices.Equal(a, run.Run) &&
		storeTool(a[0]) && path.Base(a[0]) == "env" &&
		a[1] == "-i" && a[2] == "-C" && storeObject.MatchString(a[3]) && storeTool(a[4])
}

func sealedDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func sealedInput(name, value string) []*v1.ProofRecord_Input {
	return []*v1.ProofRecord_Input{{Name: name, Identity: value, Sha256: sealedDigest([]byte(value)),
		State: v1.ProofRecord_OUTCOME_SUCCEEDED, Provenance: "controller audited Nix store closure"}}
}

// The manifest is the same physical input representation used by proof.
// There is no proof consumer, claim or verdict for a command subscription.
func (d sealedCommand) manifest() (*v1.ProofRecord_Manifest, error) {
	data, err := json.Marshal(d)
	if err != nil {
		return nil, fmt.Errorf("encode sealed declaration: %w", err)
	}
	pin := sealedDigest(data)
	m := &v1.ProofRecord_Manifest{
		Recipe:            d.Effects,
		Argv:              d.Argv,
		Directory:         d.Argv[3],
		Tree:              d.Argv[3],
		DeclarationSha256: pin,
		Coverage: &v1.ProofRecord_Coverage{
			Kind:    "command-streams",
			Basis:   pin,
			Members: []string{commandStdout, commandStderr, "exit"},
		},
		Sources:        sealedInput("store-tree", d.Argv[3]),
		SelectionBases: sealedInput("comparison", "none"),
		Dependencies:   sealedInput("closure", d.Argv[4]),
		Toolchain:      sealedInput("env", d.Argv[0]),
		Config:         sealedInput("policy", pin),
		Environment:    sealedInput("env", "empty"),
		External:       sealedInput("external", "none"),
	}
	if len(proof.InputGaps(m)) != 0 {
		return nil, proof.ErrUnavailable
	}
	m.Digest, err = proof.ManifestDigest(m)
	if err != nil {
		return nil, fmt.Errorf("digest command: %w", err)
	}
	return m, nil
}

// Keep the full canonical bytes beside the digest. Host and directory are
// the local permission boundary, even when the command changes directory.
func (c *CommandRuns) commandAction(ctx context.Context, r store.CommandRun) (string, error) {
	raw := stepGetenv(c.cfg.Environ)(sealedCommandsEnv)
	if r.LegacyWatch || raw == "" || FleetRuled(c.cfg.Pools) {
		return "", nil
	}
	var list []sealedCommand
	if err := json.Unmarshal([]byte(raw), &list, json.RejectUnknownMembers(true)); err != nil {
		c.cfg.Logger.WarnContext(ctx, "invalid sealed command configuration, running independently")
		list = nil
	}
	i := slices.IndexFunc(list, func(d sealedCommand) bool { return d.matches(r) })
	if i < 0 {
		return "", nil
	}
	step, err := c.cfg.Store.Step(ctx, r.Caller)
	if err != nil && !errors.Is(err, store.ErrNoStep) {
		return "", fmt.Errorf("command scope: %w", err)
	}
	if step.Epic != "" {
		row, lookupErr := c.cfg.Store.Epic(ctx, step.Epic)
		if errors.Is(lookupErr, store.ErrNoEpic) {
			return "", nil
		}
		if lookupErr != nil {
			return "", fmt.Errorf("read command placement: %w", lookupErr)
		}
		if remoteOnly(row) {
			return "", nil
		}
	}
	return list[i].actionKey(r, step.Epic)
}

func (d sealedCommand) actionKey(r store.CommandRun, epic string) (string, error) {
	m, err := d.manifest()
	if err != nil {
		return "", fmt.Errorf("command manifest: %w", err)
	}
	enc := proto.MarshalOptions{Deterministic: true}
	body, err := enc.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("encode command manifest: %w", err)
	}
	estimate, err := enc.Marshal(r.Signal.GetSubmitted())
	if err != nil {
		return "", fmt.Errorf("encode command estimate: %w", err)
	}
	scope, err := json.Marshal(
		[]any{"command-v1", body, r.Host, r.Repository, r.Dir, r.Argv, int64(r.Limit), epic, estimate},
	)
	if err != nil {
		return "", fmt.Errorf("encode command scope: %w", err)
	}
	return string(scope), nil
}

// A queued producer cannot silently switch to a new policy on restart.
// Already launched holders are reconciled under their original grant.
func (c *CommandRuns) checkCommandAction(ctx context.Context, r store.CommandRun) error {
	if r.State == store.CommandRunning {
		return nil
	}
	if r.Signal == nil {
		signal, err := c.cfg.Store.SignalRequest(ctx, commandRunID(r.ID))
		if err != nil {
			return fmt.Errorf("load command submission: %w", err)
		}
		r.Signal = signal
	}
	key, err := c.commandAction(ctx, r)
	if err != nil {
		return err
	}
	if key == "" || key != r.Action {
		return errors.New("shared command authority changed, submit again for a fresh placement check")
	}
	return nil
}
