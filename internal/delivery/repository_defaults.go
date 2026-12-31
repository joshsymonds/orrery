package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/vada/internal/delivery/selection"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/store"
)

// A default is a constraint on future agreements, never a lane mandate.
// Revoked distinguishes an explicit prohibition from an unconfigured project.
type repositoryPolicy struct {
	Audience     string             `json:"audience,omitempty"`
	Destinations []string           `json:"destinations,omitempty"`
	Exclusions   []string           `json:"exclusions,omitempty"`
	Timing       string             `json:"timing,omitempty"`
	Verification string             `json:"verification,omitempty"`
	Recovery     string             `json:"recovery,omitempty"`
	Provenance   string             `json:"provenance,omitempty"`
	Mandate      bool               `json:"mandate,omitempty"`
	Revoked      bool               `json:"revoked,omitempty"`
	Schedule     repositorySchedule `json:"schedule,omitempty"`
}

type repositorySchedule struct {
	Hold        bool               `json:"hold,omitempty"`
	WaitSeconds *int64             `json:"waitSeconds,omitempty"`
	Limit       *int               `json:"limit,omitempty"`
	Windows     []selection.Window `json:"windows,omitempty"`
}

type repositoryEdit struct {
	InheritLimit       bool               `json:"inheritLimit,omitempty"`
	InheritWait        bool               `json:"inheritWait,omitempty"`
	Audience           *string            `json:"audience,omitempty"`
	Verification       *string            `json:"verification,omitempty"`
	Recovery           *string            `json:"recovery,omitempty"`
	Mandate            *bool              `json:"mandate,omitempty"`
	Revoked            *bool              `json:"revoked,omitempty"`
	Hold               *bool              `json:"hold,omitempty"`
	Destinations       []string           `json:"destinations,omitempty"`
	Exclusions         []string           `json:"exclusions,omitempty"`
	RemoveDestinations []string           `json:"removeDestinations,omitempty"`
	RemoveExclusions   []string           `json:"removeExclusions,omitempty"`
	WaitSeconds        *int64             `json:"waitSeconds,omitempty"`
	Limit              *int               `json:"limit,omitempty"`
	Windows            []selection.Window `json:"windows,omitempty"`
}

type repositoryRecord struct {
	Project  string           `json:"project,omitempty"`
	Version  int64            `json:"version,omitempty"`
	Recorded int64            `json:"recorded,omitempty"`
	Policy   repositoryPolicy `json:"policy,omitempty"`
}

// Only a controller-retained checkout can substitute the original Git identity.
// In particular a path or a familiar name is never a policy key.
func (c *Controller) repositoryID(ctx context.Context, repo string, src *v1.ProjectCheckout) (string, error) {
	if src != nil && src.Repository == "" {
		return c.remoteRepositoryID(ctx, repo, src)
	}
	if src != nil && src.Repository == repo {
		key := sourceKey(&v1.ProjectEnvironment{Host: src.Host, CheckoutId: src.CheckoutId})
		if src.CheckoutId == "" || repo != filepath.Join(c.root, "projects", key) {
			return "", invalid("verify the retained project checkout")
		}
		origin := src.OriginVersion
		if origin == "" {
			origin = c.savedOrigin(key)
		}
		id, _, ok := strings.Cut(origin, ".")
		if ok && strings.HasPrefix(id, "git-") {
			return id, nil
		}
		if src.Host != c.host || workspace.CheckoutID(src.Directory) != src.CheckoutId {
			return "", nil
		}
		repo = src.Directory
	}
	return c.localRepositoryID(ctx, repo)
}

func (c *Controller) localRepositoryID(ctx context.Context, repo string) (string, error) {
	if !filepath.IsAbs(repo) {
		return "", nil
	}
	before := workspace.CheckoutID(repo)
	if before == "" {
		return "", nil
	}
	common, admin, err := workspace.Source(ctx, repo)
	if err != nil || workspace.RegistrationID(common, admin) != before || workspace.CheckoutID(repo) != before {
		return "", invalid("verify the project Git registration")
	}
	return gitProject(c.host, sourceID(common)), nil
}

func (c *Controller) repositoryDefaults(ctx context.Context, repository string) (repositoryPolicy, error) {
	id, err := c.repositoryID(ctx, repository, nil)
	if err != nil {
		return repositoryPolicy{}, err
	}
	r, err := c.readRepository(ctx, id)
	return r.Policy, err
}

func (c *Controller) readDefaults(
	ctx context.Context,
	repository string,
	checkout *v1.ProjectCheckout,
) (repositoryPolicy, error) {
	if checkout == nil || checkout.Repository != repository {
		return c.repositoryDefaults(ctx, repository)
	}
	id, err := c.repositoryID(ctx, repository, checkout)
	if err != nil {
		return repositoryPolicy{}, err
	}
	r, err := c.readRepository(ctx, id)
	return r.Policy, err
}

func (c *Controller) readRepository(ctx context.Context, id string) (repositoryRecord, error) {
	record := repositoryRecord{Project: id}
	if id == "" {
		return record, nil
	}
	row, ok, err := c.db.Delivery(ctx, "repository/"+id)
	if err != nil {
		return record, fmt.Errorf("read project defaults: %w", err)
	}
	if !ok {
		return record, nil
	}
	if err = json.Unmarshal(row.Data, &record); err != nil || record.Project != id || record.Version != row.Version {
		return repositoryRecord{}, invalid("restore the project's recorded defaults")
	}

	return record, nil
}

func (c *Controller) saveRepository(ctx context.Context, r repositoryRecord) error {
	data, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode project defaults: %w", err)
	}
	row := store.DeliveryRecord{ID: "repository/" + r.Project, Closed: true, Version: r.Version, Data: data}
	// Recover a mixed turn even after another checkout has edited the defaults.
	receipts := map[string][]byte{r.Policy.Provenance: []byte(fmt.Sprint(r.Version))}
	if err = c.db.SaveDeliveryVersion(ctx, row, nil, receipts); err != nil {
		if errors.Is(err, store.ErrDeliveryConflict) {
			return stale("project defaults changed. Check the current terms")
		}
		return fmt.Errorf("save project defaults: %w", err)
	}
	return nil
}

func (p *repositoryPolicy) display() string {
	if p.Provenance == "" {
		return "No project defaults yet. Existing limits still apply."
	}
	return fmt.Sprintf(
		"Project defaults · %s · automatic delivery %t · revoked %t\nAudience %s · destinations %v · excluded %v\nTiming %s · verification %s · recovery %s",
		p.Provenance,
		p.Mandate,
		p.Revoked,
		p.Audience,
		p.Destinations,
		p.Exclusions,
		p.Timing,
		p.Verification,
		p.Recovery,
	)
}

func (r repositoryRecord) update(edit repositoryEdit, words, message string, now int64) (repositoryRecord, error) {
	p := &r.Policy
	if err := p.editTerms(edit, words); err != nil {
		return r, err
	}
	var err error
	p.Destinations, err = editTargets(words, p.Destinations, edit.Destinations, edit.RemoveDestinations)
	if err != nil {
		return r, err
	}
	p.Exclusions, err = editTargets(words, p.Exclusions, edit.Exclusions, edit.RemoveExclusions)
	if err != nil {
		return r, err
	}
	if edit.Mandate != nil {
		p.Mandate = *edit.Mandate
	}
	if edit.Revoked != nil {
		p.Revoked = *edit.Revoked
		if p.Revoked {
			p.Mandate = false
		}
	}
	if p.Mandate && (p.Revoked || len(p.Destinations) == 0 && strings.TrimSpace(p.Audience) == "") {
		return r, invalid("resolve the prohibition and name the authorized audience or destinations")
	}
	for _, d := range p.Destinations {
		if slices.Contains(p.Exclusions, d) {
			return r, invalid(d + " is excluded. Resolve that conflict explicitly")
		}
	}
	if failure := p.applyTiming(edit); failure != nil {
		return r, failure
	}
	p.Provenance = "owner message " + message
	r.Version++
	r.Recorded = now
	return r, nil
}

func editTargets(words string, previous, add, remove []string) ([]string, error) {
	next := slices.Clone(previous)
	for _, id := range remove {
		index := slices.Index(next, id)
		if index < 0 || !shipLiteral(words, id) {
			return nil, invalid("name the exact existing destination to remove")
		}
		next = slices.Delete(next, index, index+1)
	}
	for _, id := range add {
		if !shipLiteral(words, id) {
			return nil, invalid("name each destination in the current instruction")
		}
		if !slices.Contains(next, id) {
			next = append(next, id)
		}
	}
	return next, nil
}

func (e *repositoryEdit) conflictingTiming() bool {
	return e.InheritLimit && e.Limit != nil || e.InheritWait && e.WaitSeconds != nil
}

func (p *repositoryPolicy) applyTiming(e repositoryEdit) error {
	if e.conflictingTiming() {
		return invalid("either set a timing override or restore the policy value")
	}
	t := &p.Schedule
	if e.InheritLimit {
		t.Limit = nil
	}
	if e.InheritWait {
		t.WaitSeconds = nil
	}
	if e.Hold != nil {
		t.Hold = *e.Hold
	}
	if e.Windows != nil {
		t.Windows = e.Windows
	}
	if e.WaitSeconds != nil {
		t.WaitSeconds = e.WaitSeconds
	}
	if e.Limit != nil {
		t.Limit = e.Limit
	}
	if t.WaitSeconds != nil && *t.WaitSeconds < 0 || t.Limit != nil && *t.Limit < 0 {
		return invalid("use nonnegative batch limits and waits")
	}
	if err := validTiming(t.Windows, 0, 0); err != nil {
		return invalid(err.Error())
	}
	data, err := json.Marshal(t)
	if err != nil {
		return fmt.Errorf("encode release timing: %w", err)
	}
	p.Timing = string(data)
	return nil
}

// The same live terms feed selection and the final check before a write.
// Leave the stored lane intact so a revoked or edited default cannot linger.
func (c *Controller) readRepositoryTiming(ctx context.Context, l *lane, designs []*state) error {
	var src *v1.ProjectCheckout
	for _, s := range designs {
		if s.Checkout != nil && s.Checkout.Repository == l.Repository {
			src = s.Checkout
			break
		}
	}
	policy, err := c.submissionDefaults(ctx, l.Repository, src)
	if err != nil {
		return err
	}
	l.defaults = policy
	return nil
}

func (p *repositoryPolicy) timing(repo string) *selection.Instruction {
	t := p.Schedule
	if !t.Hold && t.Limit == nil && t.WaitSeconds == nil && len(t.Windows) == 0 {
		return nil
	}
	return &selection.Instruction{
		ID:        "project defaults · " + p.Provenance,
		Authority: owner,
		Text:      p.Timing,

		Scope: selection.Scope{
			Repository: repo,
		},
		Hold:        t.Hold,
		Limit:       t.Limit,
		WaitSeconds: t.WaitSeconds,
		Windows:     t.Windows,
	}
}

func (c *Controller) repositoryBrief(ctx context.Context, s *state) string {
	policy, err := c.submissionDefaults(ctx, s.agreement().Repository, s.Checkout)
	if err != nil {
		return "\nCannot verify project limits. Resolve before publishing."
	}
	if policy.Provenance == "" {
		return ""
	}
	return "\nCurrent owner constraints. Preserve narrower agreement terms, holds and approvals. These defaults alone authorize no effect.\n" + policy.display()
}

func (p *repositoryPolicy) editTerms(edit repositoryEdit, words string) error {
	for _, field := range []struct {
		value *string
		dest  *string
	}{
		{edit.Audience, &p.Audience}, {edit.Verification, &p.Verification}, {edit.Recovery, &p.Recovery},
	} {
		if field.value != nil {
			if !strings.Contains(words, *field.value) {
				return invalid("quote the owner's terms verbatim")
			}
			*field.dest = *field.value
		}
	}
	return nil
}
