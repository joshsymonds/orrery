package delivery

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	"github.com/joshsymonds/vada/internal/store"
)

const shipAdopt = "adopt"

func (v *repositoryContext) proposalID(reply, details string) string {
	checkout := v.Checkout.GetCheckoutId()
	if v.Checkout == nil {
		checkout = workspace.CheckoutID(v.Repository)
	}
	if v.Project == "" || checkout == "" {
		return ""
	}
	return digestID(
		v.Project,
		v.Repository,
		v.Checkout.GetHost(),
		checkout,
		v.Checkout.GetOriginVersion(),
		strconv.FormatInt(v.Version, 10),
		reply,
		details,
	)
}

// Only the controller-rendered edit can supply literals on acceptance. Never
// use the surrounding suggestion, project guidance or model's next answer.
func (v *repositoryContext) proposal(details, message string, now int64) (repositoryRecord, string, error) {
	var e repositoryEdit
	dec := json.NewDecoder(strings.NewReader(details))
	dec.DisallowUnknownFields()
	if !e.decode(dec) || !e.specified() || capture.Sanitize(details).Text != details {
		return repositoryRecord{}, "", invalid("clarify the proposed defaults without private information")
	}
	text := e.describeProposal()
	if text == "" || capture.Sanitize(text).Text != text {
		return repositoryRecord{}, "", invalid("omit private or oversized terms")
	}
	next, err := v.update(e, text, message, now)
	return next, text, err
}

func (e *repositoryEdit) describeProposal() string {
	var b strings.Builder
	b.WriteString("\nProposed project defaults · unchanged until accepted")
	for _, item := range []struct {
		label string
		names []string
	}{
		{"Add destination", e.Destinations}, {"Remove destination", e.RemoveDestinations},
		{"Exclude", e.Exclusions}, {"Remove exclusion", e.RemoveExclusions},
	} {
		for _, name := range item.names {
			if !proposalLine(name) {
				return ""
			}
			fmt.Fprintf(&b, "\n%s · %s", item.label, name)
		}
	}
	for _, value := range []*string{e.Audience, e.Verification, e.Recovery} {
		if value != nil && !proposalLine(*value) {
			return ""
		}
	}
	proposalField(&b, "Audience", e.Audience)
	proposalField(&b, "Verification", e.Verification)
	proposalField(&b, "Recovery", e.Recovery)
	proposalField(&b, "Authorize automatic delivery", e.Mandate)
	proposalField(&b, "Revoke delivery", e.Revoked)
	proposalField(&b, "Hold", e.Hold)
	proposalField(&b, "Wait seconds", e.WaitSeconds)
	proposalField(&b, "Batch limit", e.Limit)
	if e.InheritLimit {
		b.WriteString("\nRestore policy batch limit")
	}
	if e.InheritWait {
		b.WriteString("\nRestore policy wait")
	}
	if e.Windows != nil {
		windows, err := json.Marshal(e.Windows)
		if err != nil {
			return ""
		}
		fmt.Fprintf(&b, "\nRelease windows · %s", windows)
	}
	return b.String()
}

// Keep a suggested value from impersonating another line of the offer.
func proposalLine(value string) bool {
	return strings.IndexFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func proposalField[T any](b *strings.Builder, label string, value *T) {
	if value != nil {
		fmt.Fprintf(b, "\n%s %v", label, *value)
	}
}

func (v *repositoryContext) offerDefaults(facts shipFacts, choice shipChoice, status string) (string, string, error) {
	if choice.Action == shipClarify {
		facts.targets = nil
		status = "No change. " + status
	}
	_, text, err := v.proposal(choice.ProposedDefaults, "", 0)
	if err != nil {
		return facts.status(status+"\nCannot offer these defaults. "+err.Error(), "")
	}
	status += text
	id := v.proposalID(status, choice.ProposedDefaults)
	if id == "" {
		return status + "\nVerify this checkout before accepting.", "", nil
	}
	facts.targets = append(
		facts.targets,
		shipTarget{Action: shipAdopt, ID: id, ProposedDefaults: choice.ProposedDefaults},
	)
	return facts.status(status, "")
}

func (c *Controller) adoptDefaults(
	ctx context.Context,
	v repositoryContext,
	choice shipChoice,
	message, words, history string,
) (string, string, error) {
	if !directInstruction(words, choice.Intent, "") || choice.Target != "" || choice.Details != "" ||
		choice.ProposedDefaults != "" {
		return "No change. Give a direct instruction to accept the displayed defaults.", "", nil
	}
	// answerService already excludes replies unseen by this device.
	var turns []store.ServiceTurn
	ref, ok := lastShipTarget(history, shipAdopt)
	if !ok || json.Unmarshal([]byte(history), &turns) != nil || len(turns) == 0 ||
		ref.ID != v.proposalID(turns[len(turns)-1].Reply, ref.ProposedDefaults) {
		return shipRefusal(invalid("ask for a fresh proposal for this checkout"))
	}
	next, text, err := v.proposal(ref.ProposedDefaults, message, c.now().UnixMilli())
	if err != nil {
		return shipRefusal(err)
	}
	if !strings.HasSuffix(turns[len(turns)-1].Reply, text) {
		return shipRefusal(invalid("ask for a fresh proposal for this checkout"))
	}
	plan := &repositoryDecision{Project: v.Project, Checkout: v.Checkout, Defaults: &next, Schedule: choice.Scheduling}
	decision := shipDecision{Repository: v.Repository, Words: words, Plan: plan}
	return c.pinRepository(ctx, v, decision, message, history)
}
