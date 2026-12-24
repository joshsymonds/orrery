package acceptance

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// The values the controller applies when an agreement leaves a Review limit unset.
const (
	defaultCapacity = 8
	defaultStarts   = 64
	defaultSeconds  = 3600
	defaultOverlap  = 20
)

// controllerActor is the author of the mandatory checks the controller ran itself.
const controllerActor = "controller"

// shortID is how much of a digest an identity within one Ledger keeps.
const shortID = 16

// digest names a value by its content.
func digest(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		// Only this package's own plain structs and strings arrive here. An empty identity matches nothing.
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func short(values ...any) string { return digest(values)[:shortID] }

// key identifies the exact subject. It leaves out the store versions, which unrelated writes advance, and what a
// check's owner may tune without changing what the check establishes.
func (s Subject) key() string {
	pinned := struct {
		Ref         Ref
		Repository  string
		Base        string
		Revision    string
		Sources     []Source
		Obligations []string
		Policy      Policy
	}{s.Ref, s.Repository, s.Base, s.Revision, nil, nil, s.Policy}
	for _, source := range s.Sources {
		source.Version = 0
		pinned.Sources = append(pinned.Sources, source)
	}
	for _, o := range s.Obligations {
		pinned.Obligations = append(pinned.Obligations, o.ID)
	}
	return digest(pinned)
}

// origin is a source Candidate with the records it was derived from.
type origin struct {
	pin       Source
	design    *v1.Design
	agreement *v1.AgreeRequest
	candidate *v1.Candidate
}

func designID(d *v1.Design) string {
	if len(d.GetAgreements()) == 0 {
		return ""
	}
	return d.Agreements[0].DesignId
}

// origin finds a Candidate's current records and refuses to continue without every input an acceptance pins.
func (in Inputs) origin(id Ref) (origin, error) {
	n := slices.IndexFunc(in.Designs, func(r Record) bool { return id.Design != "" && designID(r.Design) == id.Design })
	if n < 0 {
		return origin{}, fmt.Errorf("%w: no agreed record of Design %q", ErrInput, id.Design)
	}
	d := in.Designs[n].Design
	if d.Generation < 1 || d.Generation != int64(len(d.Agreements)) {
		return origin{}, fmt.Errorf(
			"%w: Design %q has no agreement for generation %d",
			ErrInput,
			id.Design,
			d.Generation,
		)
	}
	k := candidate(d, id.Candidate)
	if k == nil {
		return origin{}, fmt.Errorf("%w: Design %q has no Candidate %q", ErrInput, id.Design, id.Candidate)
	}
	a, e := d.Agreements[d.Generation-1], d.Environment
	if e.GetVersion() == "" || e.GetHost() == "" {
		return origin{}, fmt.Errorf("%w: Design %q has no approved environment", ErrInput, id.Design)
	}
	if !fullCommit(k.Submission.Base) || !fullCommit(k.Revision) || len(k.Submission.Changes) == 0 {
		return origin{}, fmt.Errorf("%w: Candidate %q lacks an exact base, revision or Change", ErrInput, id.Candidate)
	}
	return origin{
		design: d, agreement: a, candidate: k,
		pin: Source{
			Ref: id, Generation: d.Generation, Version: in.Designs[n].Version,
			Changes: slices.Clone(k.Submission.Changes), Base: k.Submission.Base, Revision: k.Revision,
			Policy: policy(a),
			Environment: Environment{
				Host: e.Host, Repository: e.Repository, Version: e.Version, preserved: preserved(d),
			},
		},
	}, nil
}

func candidate(d *v1.Design, id string) *v1.Candidate {
	for _, k := range d.GetCandidates() {
		if k.GetSubmission().GetId() == id {
			return k
		}
	}
	return nil
}

func change(d *v1.Design, id string) *v1.Change {
	for _, ch := range d.GetChanges() {
		if ch.GetCommission().GetId() == id {
			return ch
		}
	}
	return nil
}

func fullCommit(id string) bool {
	return (len(id) == hex.EncodedLen(sha256.Size) || len(id) == len("0000000000000000000000000000000000000000")) &&
		strings.Trim(id, "0123456789abcdef") == ""
}

// preserved lists the environment versions whose checks the owner kept. Each approval names the version it kept, and
// one that kept none ends the chain.
func preserved(d *v1.Design) []string {
	var kept []string
	for _, h := range slices.Backward(d.History) {
		if h.Cause != "environment" {
			continue
		}
		if h.Detail == "" {
			break
		}
		kept = append(kept, h.Detail)
	}
	return kept
}

func policy(a *v1.AgreeRequest) Policy {
	if a.SingleReviewer {
		return Policy{}
	}
	l := a.ReviewLimits
	p := Policy{
		Bounded:        true,
		Capacity:       cmp.Or(l.GetCapacity(), defaultCapacity),
		Starts:         cmp.Or(l.GetStarts(), defaultStarts),
		Seconds:        cmp.Or(l.GetSeconds(), defaultSeconds),
		OverlapPercent: defaultOverlap,
	}
	if l != nil && l.OverlapPercent != nil {
		p.OverlapPercent = *l.OverlapPercent
	}
	return p
}

// tightest combines the Review contracts of several sources. One bounded source bounds the combination.
func tightest(sources []Source) Policy {
	var p Policy
	for _, s := range sources {
		switch next := s.Policy; {
		case !next.Bounded:
		case !p.Bounded:
			p = next
		default:
			p.Capacity = min(p.Capacity, next.Capacity)
			p.Starts = min(p.Starts, next.Starts)
			p.Seconds = min(p.Seconds, next.Seconds)
			p.OverlapPercent = min(p.OverlapPercent, next.OverlapPercent)
		}
	}
	return p
}

// superseded says why the Candidate no longer represents its Changes under the current agreement.
func (o origin) superseded() string {
	k := o.candidate
	if k.Generation != o.design.Generation && k.RetainedGeneration != o.design.Generation {
		return fmt.Sprintf("submitted under generation %d and not retained for generation %d",
			k.Generation, o.design.Generation)
	}
	if k.Submission.Base != o.agreement.Base {
		return "the agreed base changed to " + o.agreement.Base
	}
	for _, id := range k.Submission.Changes {
		if ch := change(o.design, id); ch.GetCandidate() != k.Submission.Id {
			return fmt.Sprintf("Change %s now stands on Candidate %q", id, ch.GetCandidate())
		}
	}
	return ""
}

func signature(kind Kind, command string, occurrence int) string {
	return short(kind, command, occurrence)
}

func obligation(kind Kind, command string, occurrence int, e Environment) Obligation {
	sig := signature(kind, command, occurrence)
	return Obligation{
		ID: short(sig, e.Host, e.Version), Kind: kind, Occurrence: occurrence, Signature: sig,
		Command: capture.Sanitize(command).Text, Host: e.Host, Environment: e.Version,
	}
}

// occurrence counts the equal commands before the nth.
func occurrence(commands []string, n int) int {
	count := 0
	for _, prior := range commands[:n] {
		if prior == commands[n] {
			count++
		}
	}
	return count
}

// obligations lists every occurrence of every mandatory check the sources owe. The same occurrence of a command in the
// same environment is one obligation, whichever Designs agreed it.
func obligations(sources []origin) []Obligation {
	var all []Obligation
	for _, s := range sources {
		for n, command := range s.agreement.Checks {
			o := obligation(KindCheck, command, occurrence(s.agreement.Checks, n), s.pin.Environment)
			o.TimeoutSeconds = s.agreement.CheckTimeoutSeconds
			slot := Slot{Design: s.pin.Design, Generation: s.pin.Generation, Index: n}
			at := slices.IndexFunc(all, func(other Obligation) bool { return other.ID == o.ID })
			if at < 0 {
				o.Owed = []Slot{slot}
				all = append(all, o)
				continue
			}
			if limit := all[at].TimeoutSeconds; limit == 0 || o.TimeoutSeconds != 0 && o.TimeoutSeconds < limit {
				all[at].TimeoutSeconds = o.TimeoutSeconds
			}
			if !slices.Contains(all[at].Owed, slot) {
				all[at].Owed = append(all[at].Owed, slot)
			}
		}
	}
	return all
}

// interfaces lists the new checks of a combination, once for each environment a source runs in.
func interfaces(checks []InterfaceCheck, sources []Source) []Obligation {
	var all []Obligation
	for _, s := range sources {
		for _, check := range checks {
			o := obligation(KindInterface, check.Command, 0, s.Environment)
			o.Interface, o.Assertion = check.ID, check.Assertion
			if !slices.ContainsFunc(all, func(other Obligation) bool { return other.ID == o.ID }) {
				all = append(all, o)
			}
		}
	}
	return all
}

// checkIndex reads the agreement's command index from a mandatory check ID the controller issued.
func checkIndex(id string) int {
	const position = 2
	fields := strings.Split(id, "/")
	if len(fields) <= position {
		return -1
	}
	n, err := strconv.Atoi(fields[position])
	if err != nil {
		return -1
	}
	return n
}

// position returns where the current agreement requires the check that id names under an earlier generation, or -1.
func (o origin) position(generation int64, id string) int {
	if generation < 1 || generation > int64(len(o.design.Agreements)) {
		return -1
	}
	commands, n := o.design.Agreements[generation-1].Checks, checkIndex(id)
	if n < 0 || n >= len(commands) {
		return -1
	}
	want := occurrence(commands, n)
	for i, command := range o.agreement.Checks {
		if command == commands[n] && occurrence(o.agreement.Checks, i) == want {
			return i
		}
	}
	return -1
}

// verify requires the subject's commits to exist and descend from its base.
func (s Subject) verify(ctx context.Context) error {
	for _, ancestor := range append([]string{s.Base}, revisions(s.Sources)...) {
		ok, err := workspace.Contains(ctx, s.Repository, s.Revision, ancestor)
		if errors.Is(err, workspace.ErrRevision) || err == nil && !ok {
			return fmt.Errorf("%w: revision %s does not hold %s in %s", ErrInput, s.Revision, ancestor, s.Repository)
		}
		if err != nil {
			return fmt.Errorf("verify retained subject: %w", err)
		}
	}
	return nil
}

func revisions(sources []Source) []string {
	all := make([]string, 0, len(sources))
	for _, s := range sources {
		all = append(all, s.Revision)
	}
	return all
}
