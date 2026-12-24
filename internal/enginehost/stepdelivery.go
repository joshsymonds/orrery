package enginehost

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/store"
)

// ErrDeliveryStarted reports a delivery start whose execution id is taken: a step or another session is stored under
// it, or a start or a sweep holds it now. Nothing was started or changed. Read the step with Steps.Status: a stored
// step is the execution, and store.ErrNoStep means the id was only held, so the start can be tried again.
var ErrDeliveryStarted = errors.New("delivery execution id is already in use")

// ErrBadDelivery reports a delivery start that is refused before anything is stored: a bad execution id, a blank
// purpose, a caller, or a schema that is not the closed two-field return whose status names the done value. It also
// reports any other start whose done value carries the mark of a delivery row.
var ErrBadDelivery = errors.New("delivery start is refused")

// ErrDeliveryRefused reports a prompt to a delivery execution that StepsConfig.DeliveryAllowed refused. Nothing was sent.
// It comes with ErrSessionBusy when a turn still runs, which goes on, and with ErrStepNotRunning once the refusal has
// ended the execution.
var ErrDeliveryRefused = errors.New(
	"delivery execution is no longer allowed to continue; inspect its Design, and retry the execution once it is active",
)

// deliveryRefusedReason is the reason of a delivery execution that ended stopped because it may not continue.
const deliveryRefusedReason = "no further prompt was sent: the delivery execution is no longer allowed to continue; " +
	"retry it once its Design is active"

// deliveryDoneMark opens the done value stored with a delivery execution. It is how a restart tells the execution from
// an ordinary step, and no other start may carry it (see checkDelivery).
const deliveryDoneMark = "orrery-delivery:"

// deliverySummaryField is the second of the two fields a delivery return holds, after its status.
const deliverySummaryField = "summary"

// deliveryDone returns the done value of a stored row, and whether the row is a delivery execution.
func deliveryDone(stored string) (doneValue string, delivery bool) {
	return strings.CutPrefix(stored, deliveryDoneMark)
}

// storedDone returns the done value start is stored with.
func storedDone(start StepStart) string {
	done := cmp.Or(start.DoneValue, stepDefaultDone)
	if start.DeliveryID != "" {
		return deliveryDoneMark + done
	}
	return done
}

// checkDelivery refuses a start that misuses the delivery fields, with an error matching ErrBadDelivery. A start with no
// DeliveryID is refused only when its done value carries the mark of a delivery row.
func checkDelivery(start StepStart) error {
	if start.Conversation && (start.DeliveryID == "" || !start.ReadOnly || start.Schema != "") {
		return fmt.Errorf("%w: conversation needs a read-only delivery execution without a schema", ErrBadDelivery)
	}
	if start.DeliveryID == "" {
		if strings.HasPrefix(start.DoneValue, deliveryDoneMark) {
			return fmt.Errorf("%w: a done value cannot start with %q", ErrBadDelivery, deliveryDoneMark)
		}
		return nil
	}
	if err := checkID(start.DeliveryID); err != nil {
		return fmt.Errorf("%w: execution id %q: %w", ErrBadDelivery, start.DeliveryID, err)
	}
	if strings.TrimSpace(start.Purpose) == "" {
		return fmt.Errorf("%w: it needs a purpose", ErrBadDelivery)
	}
	if start.Caller != (store.Caller{}) {
		return fmt.Errorf("%w: the controller reads its end, so it takes no caller", ErrBadDelivery)
	}
	if start.Conversation {
		return nil
	}
	return checkDeliverySchema(start.Schema, cmp.Or(start.DoneValue, stepDefaultDone))
}

// checkDeliverySchema accepts only the closed return of a status with a fixed vocabulary, which holds done, and a
// summary. An open vocabulary would make an unknown status a valid, and so a terminal, return.
func checkDeliverySchema(schema, done string) error {
	root, err := schemaCompile(schema)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBadDelivery, err)
	}
	fields := []string{"status", deliverySummaryField}
	properties, hasProperties := root["properties"].(map[string]any)
	required, hasRequired := root["required"].([]any)
	summary, hasSummary := schemaProperty(root, deliverySummaryField)
	closed := hasProperties && hasRequired && root["additionalProperties"] == false &&
		slices.Equal(schemaSortedKeys(properties), fields)
	for _, field := range fields {
		closed = closed && slices.Contains(required, any(field))
	}
	if !closed || !hasSummary || summary["type"] != schemaString {
		return fmt.Errorf("%w: its schema must require exactly status and summary, both strings, and allow no other",
			ErrBadDelivery)
	}
	status, hasStatus := schemaProperty(root, "status")
	vocabulary, hasEnum := status[enumKey].([]any)
	if !hasStatus || !hasEnum || !slices.Contains(vocabulary, any(done)) {
		return fmt.Errorf("%w: its schema must list each status in an enum that holds the done value %q",
			ErrBadDelivery, done)
	}
	return nil
}

// checkDeliveryFree refuses, with an error matching ErrDeliveryStarted, an execution id that a sessions row has, a
// step's among them. The caller holds id, so no start stores it between this read and its own.
func (s *Steps) checkDeliveryFree(ctx context.Context, id string) error {
	_, found, err := s.store.CallerSession(ctx, store.Caller{Session: id})
	if err != nil {
		return fmt.Errorf("look up delivery execution %s: %w", id, err)
	}
	if found {
		return fmt.Errorf("%w: %s", ErrDeliveryStarted, id)
	}
	return nil
}

func (s *Steps) afterStore(id, done string) func() {
	if _, delivery := deliveryDone(done); !delivery || s.deliveryStored == nil {
		return s.stored
	}
	return func() {
		if s.stored != nil {
			s.stored()
		}
		s.deliveryStored(id)
	}
}
