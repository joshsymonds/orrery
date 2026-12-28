package delivery

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

const shipLift = "lift"
const shipAnswer = "answer"
const shipRetry = "retry"

func (f *shipFacts) resolve(choice shipChoice, words, history string) (shipTarget, bool) {
	var none shipTarget
	clause, direct := instructionClause(words, choice.Intent, choice.Target)
	if !direct {
		return none, false
	}
	named, valid := f.address(choice.Action, clause)
	if !valid {
		return none, false
	}
	if named != "" {
		for _, t := range f.targets {
			if t.Action == choice.Action && t.ID == named && choice.Target == named {
				return t, true
			}
		}
		return none, false
	}
	t, ok := lastShipTarget(history, choice.Action)
	return t, ok && (choice.Target == "" || choice.Target == t.ID) && slices.Contains(f.targets, t)
}

// An explicit address takes precedence over a conversational reference.
// Reject multiple addresses and partial matches, even if the model picked one.
func (f *shipFacts) address(action, words string) (string, bool) {
	var named string
	for _, word := range strings.Fields(words) {
		id := strings.Trim(word, "(),:;!")
		// Periods are legal at either end of an ID. Prefer the literal
		// spelling over treating a final period as sentence punctuation.
		if strings.HasSuffix(id, ".") && !slices.Contains(f.holdIDs, id) &&
			!slices.ContainsFunc(f.targets, func(t shipTarget) bool { return t.ID == id }) {
			id = strings.TrimSuffix(id, ".")
		}
		if action == shipAnswer && answerData(id) {
			continue
		}
		if strings.Contains(id, "?") {
			return "", false
		}
		if !strings.Contains(id, "/") {
			continue
		}
		if named != "" && named != id {
			return "", false
		}
		named = id
	}
	return named, true
}

// Losing one of two choices must never disambiguate the owner's words.
func lastShipTarget(history, action string) (shipTarget, bool) {
	var turns []struct {
		References string `json:"references"`
	}
	var prior []shipTarget
	var selected shipTarget
	if json.Unmarshal([]byte(history), &turns) != nil || len(turns) == 0 ||
		json.Unmarshal([]byte(turns[len(turns)-1].References), &prior) != nil {
		return selected, false
	}
	for _, p := range prior {
		if p.Action != action {
			continue
		}
		if selected.ID != "" {
			return selected, false
		}
		selected = p
	}
	return selected, selected.ID != ""
}

type shipDecision struct {
	Repository string     `json:"repository"`
	Words      string     `json:"words"`
	Target     shipTarget `json:"target"`
}

// The operation ledger is per Design. Pin its address before the first write
// so retrying after a lost reply cannot select another Design, even if the
// original has since been Delivered and disappeared from the open index.
func (c *Controller) commitShipDecision(
	ctx context.Context,
	key, repository, messageID, words string,
	t shipTarget,
) (string, string, error) {
	data, err := json.Marshal(shipDecision{repository, words, t})
	if err != nil {
		return "", "", fmt.Errorf("encode Shipper decision: %w", err)
	}
	row := store.DeliveryRecord{ID: key, Version: 1, Closed: true, Data: data}
	if err = c.db.SaveDeliveryVersion(ctx, row, nil, nil); err != nil {
		return "", "", fmt.Errorf("save Shipper decision: %w", err)
	}
	return c.applyShipDecision(ctx, row, repository, messageID, words)
}

func (c *Controller) applyShipDecision(
	ctx context.Context,
	row store.DeliveryRecord,
	repository, messageID, words string,
) (string, string, error) {
	var d shipDecision
	if err := json.Unmarshal(row.Data, &d); err != nil {
		return "", "", fmt.Errorf("read Shipper intent: %w", err)
	}
	if d.Repository != repository || d.Words != words {
		return "", "", invalid("Shipper message identity was reused")
	}
	t := d.Target
	m := &v1.ControlRequest{DesignId: t.Design, Generation: t.Generation, OperationId: "shipchat-" + messageID}
	var reply string
	switch t.Action {
	case shipLift:
		m.Action = &v1.ControlRequest_Shipping{Shipping: &v1.ShippingInstruction{Text: words, Withdraw: t.ID}}
		reply = "Lifted hold " + t.ID + ". Other holds and publication requirements still apply."
	case shipRetry:
		m.Action = &v1.ControlRequest_Retry{Retry: t.Execution}
		reply = "Replacement Shipper queued for " + t.Candidate + ". Publication still needs confirmation."
	case shipAnswer:
		q := &v1.Signal{Event: t.Event, QuestionId: strings.TrimPrefix(t.ID, t.Design+"/"), Detail: words}
		m.Action = &v1.ControlRequest_Signal{Signal: q}
		reply = "Recorded your answer to " + t.ID + " for Release " + t.Candidate + "."
	default:
		return "", "", invalid("unknown Shipper decision")
	}
	out := new(v1.ControlResponse)
	err := c.write(ctx, owner, m, out, func(s *state) error {
		if failure := c.checkShipTarget(ctx, s, repository, t); failure != nil {
			return failure
		}
		if t.Action == shipAnswer {
			s.routeShipAnswer(t)
		}
		if failure := c.control(ctx, s, m, out); failure != nil {
			return failure
		}
		out.Version = s.version + 1
		c.history(s, owner, m.OperationId, actionName(m), controlDetail(m), subject(designKind, s.id))
		return nil
	})
	if err != nil {
		switch connect.CodeOf(err) {
		case connect.CodeFailedPrecondition,
			connect.CodePermissionDenied,
			connect.CodeInvalidArgument,
			connect.CodeAlreadyExists:
			return "No change. " + err.Error(), "", nil
		default:
			return "", "", err
		}
	}
	return reply, "", nil
}

func (c *Controller) checkShipTarget(ctx context.Context, s *state, repository string, t shipTarget) error {
	if s.closed() || s.Generation != t.Generation || s.agreement().Repository != repository {
		return stale("the Design changed")
	}
	l, failure := c.loadLane(ctx, laneID(repository))
	if failure != nil {
		return failure
	}
	if l.Repository != "" && l.Repository != repository {
		return denied("wrong shipping repository")
	}
	// Recheck inside the same Design gate that writes the operation receipt.
	if !slices.Contains(c.shipFacts(l, []*state{s}).targets, t) {
		return stale("that hold or question is no longer current")
	}
	return nil
}

// A site URL, path or query suffix can be part of the answer itself.
func answerData(word string) bool {
	if strings.HasSuffix(word, "?") {
		return false
	}
	if strings.HasPrefix(word, "/") || strings.HasPrefix(word, "./") || strings.HasPrefix(word, "../") {
		return true
	}
	if strings.HasPrefix(word, "?") {
		return strings.Contains(word, "=") && !strings.Contains(word[1:], "?")
	}
	u, err := url.Parse(word)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}
