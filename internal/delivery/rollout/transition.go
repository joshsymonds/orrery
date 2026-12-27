package rollout

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

// RestoreAction is the action of every change that a restoration makes. No other grant covers it.
const RestoreAction = "restore"

// Resource identifies one thing that a transition changes or examines, apart from the host that a command runs on.
type Resource struct {
	// Kind is a word such as "git-ref", "service" or "announcement".
	Kind string `json:"kind"`
	// ID is the identity within its kind. It is compared in full.
	ID string `json:"id"`
}

// Key is the one encoding of a Resource. A Kind has no colon, so two resources never share a Key.
func (r Resource) Key() string { return r.Kind + ":" + r.ID }

func (r Resource) validate() error {
	if r.Kind == "" || strings.ContainsAny(r.Kind, ": \t\n") || strings.TrimSpace(r.ID) == "" {
		return fmt.Errorf("resource %q needs a kind without colons or spaces, and an id", r.Key())
	}
	return nil
}

// Reach is one effect that a Binding can have, as whoever approved the Binding stated it.
type Reach struct {
	Kind string `json:"kind"`
	// ID is a resource's identity, or a pattern in the form of path.Match.
	ID     string `json:"id"`
	Action string `json:"action"`
	// Optional marks an effect that depends on the arguments. Any other one happens at every run.
	Optional bool `json:"optional,omitempty"`
	// Exposes names what can take up the effect without this Release, while the resource has it.
	Exposes []Exposure `json:"exposes,omitempty"`
}

func (r Reach) covers(c Change) bool {
	matched, err := path.Match(r.ID, c.ID)
	return r.Kind == c.Kind && r.Action == c.Action && (r.ID == c.ID || err == nil && matched)
}

// Binding is an approved way to run a command. The approval pins it, whatever a Candidate contains.
type Binding struct {
	ID string `json:"id"`
	// Command is the start of the argument list. A Call adds the rest.
	Command []string `json:"command"`
	// Host is the machine that runs the command, which need not be where its effects are. Empty is the controller's.
	Host string `json:"host,omitempty"`
	// Writes are the effects of the command. A Binding without any only reads.
	Writes []Reach `json:"writes,omitempty"`
	// Enforces states that the command changes nothing unless each resource holds the expected identity it is given.
	Enforces bool `json:"enforces,omitempty"`
	// Synchronous states that its writes have ended when the command has.
	Synchronous bool `json:"synchronous,omitempty"`
	// Repeatable states that a second run for the same operation has no second effect.
	Repeatable bool `json:"repeatable,omitempty"`
	// Source names the approval, Revision the commit that supplies helper files, and Environment the approved profile.
	// The controller fills them in when it freezes a Transition.
	Source      string `json:"source,omitempty"`
	Revision    string `json:"revision,omitempty"`
	Environment string `json:"environment,omitempty"`
}

// Same reports whether two approvals define the same command with the same effects.
func (b Binding) Same(other Binding) bool {
	b.Source, b.Revision, b.Environment = other.Source, other.Revision, other.Environment
	same, err := equal(b, other)
	return err == nil && same
}

// Validate refuses a Binding that leaves its command or an effect undefined.
func (b Binding) Validate() error {
	if b.ID == "" || len(b.Command) == 0 || b.Command[0] == "" {
		return errors.New("name the binding and its command")
	}
	for _, w := range b.Writes {
		if err := (Resource{w.Kind, w.ID}).validate(); err != nil {
			return fmt.Errorf("binding %s: %w", b.ID, err)
		}
		if slices.ContainsFunc(w.Exposes, func(e Exposure) bool { return e.Resource == "" || e.How == "" }) {
			return fmt.Errorf(
				"binding %s: name each resource that %s:%s exposes and how that picks it up",
				b.ID,
				w.Kind,
				w.ID,
			)
		}
		if _, err := path.Match(w.ID, ""); err != nil || w.Action == "" {
			return fmt.Errorf("binding %s: effect on %s:%s needs an action and a valid pattern", b.ID, w.Kind, w.ID)
		}
	}
	return nil
}

// Call is one command: a Binding and the arguments of this use.
type Call struct {
	Binding Binding  `json:"binding"`
	Args    []string `json:"args,omitempty"`
}

// Argv returns the whole command.
func (c Call) Argv() []string { return slices.Concat(c.Binding.Command, c.Args) }

func (c Call) validate(reads bool) error {
	if err := c.Binding.Validate(); err != nil {
		return err
	}
	if reads && len(c.Binding.Writes) > 0 {
		return fmt.Errorf("binding %s can write, so it cannot serve as an observation", c.Binding.ID)
	}
	return nil
}

// Read is how the identity of one resource is observed. It never uses the binding that writes.
type Read struct {
	Call
	// Pattern is a regular expression with one group, which selects the identity from the output. Without it the whole
	// trimmed output is the identity.
	Pattern string `json:"pattern,omitempty"`
	// EmptyIsAbsent takes a successful run without output as proof that the resource is not there.
	EmptyIsAbsent bool `json:"emptyIsAbsent,omitempty"`
}

// Change is one effect of a Transition, direct or not.
type Change struct {
	Resource

	// Action says what happens to the resource, such as "publish", "migrate" or "announce". Authority is given by
	// action and resource.
	Action string `json:"action"`
	// Expect is the identity that may be replaced, and Desired the one that the change establishes. They are the same for
	// an effect that the command always has and that has nothing to change this time.
	Expect  string `json:"expect,omitempty"`
	Desired string `json:"desired"`
	// Indirect marks a consequence of the command that is not its purpose.
	Indirect bool `json:"indirect,omitempty"`
	Read     Read `json:"read"`
}

// keeps reports an effect that is in place already and has to stay so.
func (c Change) keeps() bool { return c.Expect == c.Desired }

// Authority names the permission that the change needs.
func (c Change) Authority() string { return c.Action + " " + c.Key() }

// Probe is one health criterion that a read-only command examines. It is judged like a Check.
type Probe struct {
	Name string `json:"name"`
	Call
	Expect string `json:"expect,omitempty"`
}

// Recovery is what the host of a command does by itself when the controller does not come back to judge the result.
type Recovery struct {
	// WithinSeconds is how long the host waits for the controller, from the dispatch.
	WithinSeconds int64 `json:"withinSeconds"`
	// Health decides whether anything is wrong. The host restores nothing while it passes.
	Health Probe `json:"health"`
	// Restore puts the earlier state back. Its binding says at which of the changed resources. It runs only under a permit
	// for RestoreAction on each of those, only while every changed resource still has its desired identity, and only if
	// Compatible passes, which has to hold beside whatever stays.
	Restore    *Call  `json:"restore,omitempty"`
	Compatible *Probe `json:"compatible,omitempty"`
}

// Transition is one planned operation. It is frozen when it is proposed.
type Transition struct {
	// ID is the plan's own name for the operation, unique within the Release.
	ID     string `json:"id"`
	Reason string `json:"reason"`
	// Step names the step of the Release's plan that the operation carries out, or is empty.
	Step string `json:"step,omitempty"`
	// Subject is the accepted revision or artifact that the operation is about.
	Subject string `json:"subject"`
	// Policy identifies the policy in force when the operation was frozen.
	Policy string `json:"policy,omitempty"`
	// Evidence names the Observations that the plan rests on.
	Evidence []string `json:"evidence,omitempty"`
	// After lists transitions that must be confirmed and healthy first.
	After []string `json:"after,omitempty"`
	// Replaces names earlier transitions that were refused or settled without reaching all they should have.
	Replaces []string `json:"replaces,omitempty"`
	// Restores names the transition whose effects this one undoes.
	Restores string `json:"restores,omitempty"`
	// Reverses names the transition that this one undoes after others have built on it, by a new state instead of the
	// earlier one.
	Reverses string `json:"reverses,omitempty"`
	// Apply is the command that has all of Changes as its effects. Without it the transition only establishes that the
	// desired state is there.
	Apply   *Call    `json:"apply,omitempty"`
	Changes []Change `json:"changes"`
	Probes  []Probe  `json:"probes,omitempty"`
	// DeadlineSeconds bounds the command, then the wait for its effects, then the verification.
	DeadlineSeconds int64 `json:"deadlineSeconds"`
	// RetrySeconds is the pause between looks. Zero allows one look.
	RetrySeconds int64 `json:"retrySeconds,omitempty"`
	// StartSeconds is how long after its permit the command may still start, with everything its host has to prepare. Zero
	// is one minute. A hold that lands meanwhile no longer reaches another host.
	StartSeconds int64 `json:"startSeconds,omitempty"`
	// Expires ends the operation if its command has not started by then, whatever the grants say.
	Expires  time.Time `json:"expires,omitzero"`
	Recovery *Recovery `json:"recovery,omitempty"`
	// Told has read-only access to rollout resources and the same ORRERY_ variables as Apply. It can coordinate
	// the incident delivery receipt and prints "told" if another route reached the owner.
	Told *Call `json:"told,omitempty"`
}

// StartBy is the last moment at which a command permitted now may start. It is always finite. The permit and the
// operation can each end it sooner.
func (t *Transition) StartBy(now, permitted time.Time) time.Time {
	by := now.Add(startWithin)
	if t.StartSeconds > 0 {
		by = now.Add(time.Duration(t.StartSeconds) * time.Second)
	}
	for _, end := range []time.Time{permitted, t.Expires} {
		if !end.IsZero() && end.Before(by) {
			by = end
		}
	}
	return by
}

// Undoes reports whether the transition takes an earlier effect back.
func (t *Transition) Undoes() bool { return t.Restores != "" || t.Reverses != "" }

func (t *Transition) expired(now time.Time) bool {
	return !t.Expires.IsZero() && !now.Before(t.Expires)
}

func (t *Transition) limit() time.Duration { return time.Duration(t.DeadlineSeconds) * time.Second }

func (t *Transition) pause() time.Duration { return time.Duration(t.RetrySeconds) * time.Second }

// Resources lists what the transition changes.
func (t *Transition) Resources() []Resource {
	out := make([]Resource, 0, len(t.Changes))
	for _, c := range t.Changes {
		out = append(out, c.Resource)
	}
	return out
}

func (t *Transition) change(r Resource) *Change {
	for n := range t.Changes {
		if t.Changes[n].Resource == r {
			return &t.Changes[n]
		}
	}
	return nil
}

// Calls lists every command the transition can run.
func (t *Transition) Calls() []Call {
	var out []Call
	if t.Apply != nil {
		out = append(out, *t.Apply)
	}
	for _, c := range t.Changes {
		out = append(out, c.Read.Call)
	}
	for _, p := range t.Probes {
		out = append(out, p.Call)
	}
	if r := t.Recovery; r != nil {
		out = append(out, r.Health.Call)
		if r.Restore != nil {
			out = append(out, *r.Restore)
		}
		if r.Compatible != nil {
			out = append(out, r.Compatible.Call)
		}
	}
	if t.Told != nil {
		out = append(out, *t.Told)
	}
	return out
}

// operationID identifies the operation for every Design, after every restart and to the external system.
func (l *Ledger) operationID(transition string) string {
	parts := []string{l.Release, "transition", transition}
	if l.Series != "" {
		parts = append(parts, l.Series)
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%q", parts))
	return "operation-" + hex.EncodeToString(sum[:16])
}

// Validate refuses a transition that leaves an effect, its authority or its evidence undefined.
func (t *Transition) Validate() error {
	if t.ID == "" || t.Reason == "" || t.Subject == "" || len(t.Changes) == 0 {
		return errors.New("name the transition, its reason, its subject and each resource it changes")
	}
	if t.Restores != "" && t.Reverses != "" {
		return errors.New("a transition restores or reverses, not both")
	}
	if t.DeadlineSeconds <= 0 || t.RetrySeconds < 0 || t.StartSeconds < 0 {
		return errors.New("give the transition a deadline in seconds")
	}
	if err := t.validateChanges(); err != nil {
		return err
	}
	if err := t.validateProbes(); err != nil {
		return err
	}
	if err := t.validateApply(); err != nil {
		return err
	}
	return t.validateRecovery()
}

func (t *Transition) validateChanges() error {
	seen := map[Resource]bool{}
	for _, c := range t.Changes {
		if err := t.validateChange(c); err != nil {
			return err
		}
		if seen[c.Resource] {
			return fmt.Errorf("%s appears twice", c.Key())
		}
		seen[c.Resource] = true
	}
	if t.Apply != nil && !slices.ContainsFunc(t.Changes, func(c Change) bool { return !c.keeps() }) {
		return errors.New("the command would change nothing; leave it out to establish that the desired state is there")
	}
	return nil
}

// validateProbes checks what examines the result and what says that somebody was told of it. None of it may write.
func (t *Transition) validateProbes() error {
	names := map[string]bool{}
	for _, p := range t.Probes {
		if err := p.validate(); err != nil {
			return err
		}
		if names[p.Name] {
			return fmt.Errorf("probe %q appears twice", p.Name)
		}
		names[p.Name] = true
	}
	if t.Told != nil {
		if err := t.Told.validate(true); err != nil {
			return fmt.Errorf("told: %w", err)
		}
	}
	return nil
}

func (p Probe) validate() error {
	if p.Name == "" {
		return errors.New("name each probe")
	}
	if err := p.Call.validate(true); err != nil {
		return fmt.Errorf("probe %s: %w", p.Name, err)
	}
	return nil
}

func (t *Transition) validateChange(c Change) error {
	if err := c.validate(); err != nil {
		return err
	}
	if c.Action == "" || c.Desired == "" {
		return fmt.Errorf("%s needs an action and a desired identity", c.Key())
	}
	if (c.Action == RestoreAction) != (t.Restores != "") {
		return fmt.Errorf("%s: only a transition that restores another has the action %q", c.Key(), RestoreAction)
	}
	if err := c.Read.validate(true); err != nil {
		return fmt.Errorf("read %s: %w", c.Key(), err)
	}
	if _, err := c.Read.expression(); err != nil {
		return fmt.Errorf("read %s: %w", c.Key(), err)
	}
	if t.Apply != nil && c.Expect == "" {
		return fmt.Errorf("%s needs the identity that may be replaced", c.Key())
	}
	return nil
}

// validateApply holds the planned effects against those that the approval of the command states.
func (t *Transition) validateApply() error {
	if t.Apply == nil {
		if t.Undoes() {
			return errors.New("undoing something needs a command")
		}
		return nil
	}
	b := t.Apply.Binding
	if err := t.Apply.validate(false); err != nil {
		return err
	}
	return b.causes(t.Changes)
}

// causes refuses a command that does not compare before it writes, that lacks a planned effect or that has another one.
func (b Binding) causes(changes []Change) error {
	if !b.Enforces {
		return fmt.Errorf("binding %s does not enforce the expected state when it writes", b.ID)
	}
	for _, c := range changes {
		if !slices.ContainsFunc(b.Writes, func(w Reach) bool { return w.covers(c) }) {
			return fmt.Errorf("binding %s is not approved to %s", b.ID, c.Authority())
		}
	}
	for _, w := range b.Writes {
		if !w.Optional && !slices.ContainsFunc(changes, w.covers) {
			return fmt.Errorf("binding %s also has the effect %s %s:%s, which the plan leaves out",
				b.ID, w.Action, w.Kind, w.ID)
		}
	}
	return nil
}

func (t *Transition) validateRecovery() error {
	r := t.Recovery
	if r == nil {
		return nil
	}
	if t.Apply == nil || len(t.Probes) == 0 || r.WithinSeconds <= 0 {
		return errors.New("a recovery needs a command, a probe that the controller judges it by, and a time limit")
	}
	if err := r.Health.validate(); err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	if err := t.reachable(); err != nil {
		return err
	}
	if r.Restore == nil {
		return nil
	}
	if err := r.Restore.validate(false); err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	if r.Compatible == nil {
		return errors.New("recovery: say how the host establishes that the earlier state is still compatible")
	}
	if err := r.Compatible.validate(); err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	back := t.Restoration()
	if len(back) == 0 {
		return fmt.Errorf(
			"recovery: binding %s is not approved to restore any resource of the transition",
			r.Restore.Binding.ID,
		)
	}
	if err := r.Restore.Binding.causes(back); err != nil {
		return fmt.Errorf("recovery: %w", err)
	}
	return nil
}

// Restoration lists what the host puts back when it recovers by itself: the changes that the approval of the restoring
// command covers. The others stay, which is what Compatible examines.
func (t *Transition) Restoration() []Change {
	if t.Recovery == nil || t.Recovery.Restore == nil {
		return nil
	}
	var out []Change
	for _, c := range t.Changes {
		c.Action = RestoreAction
		if slices.ContainsFunc(t.Recovery.Restore.Binding.Writes, func(w Reach) bool { return w.covers(c) }) {
			out = append(out, c)
		}
	}
	return out
}

// restorable reports whether the host can put the earlier state of a resource back.
func (t *Transition) restorable(r Resource) bool {
	return slices.ContainsFunc(t.Restoration(), func(c Change) bool { return c.Resource == r })
}

// reachable refuses a recovery that the host of the command could not carry out from its own record.
func (t *Transition) reachable() error {
	home := t.Apply.Binding
	calls := []Call{t.Recovery.Health.Call}
	for _, c := range t.Changes {
		calls = append(calls, c.Read.Call)
	}
	if t.Recovery.Restore != nil {
		calls = append(calls, *t.Recovery.Restore)
	}
	if t.Recovery.Compatible != nil {
		calls = append(calls, t.Recovery.Compatible.Call)
	}
	for _, call := range calls {
		b := call.Binding
		if b.Host != home.Host || b.Revision != home.Revision || b.Environment != home.Environment {
			return fmt.Errorf("recovery: binding %s does not run where %s does, with the same files", b.ID, home.ID)
		}
	}
	return nil
}
