package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The Director interprets the owner's words. The store checks provenance and
// freshness under the same write lock as the version and working conversation.
func checkBeginMessage(
	ctx context.Context,
	db sqlcgen.DBTX,
	current *v1.DeliveryRecord,
	req *v1.DeliveryDecideRequest,
	session string,
) (err error) {
	denied := fmt.Errorf(
		"%w: begin requires an explicit delivered owner message after this proposal, quoted in full",
		ErrDeliveryAuthority,
	)
	decisions := current.GetDecisions()
	if len(decisions) == 0 || strings.TrimSpace(req.GetQuote()) == "" {
		return denied
	}
	proposal := decisions[len(decisions)-1].GetAt()
	rows, err := db.QueryContext(ctx, `SELECT m.id,m.body FROM client_messages m
 JOIN devices d ON d.id=m.device WHERE m.kind='say' AND m.target=$1 AND m.state='delivered' AND m.received>$2
 ORDER BY m.received DESC,m.source_ordinal DESC`, "session:"+session, proposal)
	if err != nil {
		return fmt.Errorf("read owner messages: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var id string
		var raw []byte
		if scanErr := rows.Scan(&id, &raw); scanErr != nil {
			return fmt.Errorf("read owner message: %w", scanErr)
		}
		msg := new(v1.ClientMessage)
		if proto.Unmarshal(raw, msg) != nil || msg.GetComposed() != 0 && msg.GetComposed() <= proposal {
			continue
		}
		say := msg.GetSay()
		if say.GetId() != session || say.GetText() != req.GetQuote() {
			continue
		}
		if about := say.GetAbout(); about != "" && about != current.GetDesign() && about != current.GetContract() {
			continue
		}
		req.Reason += fmt.Sprintf(" (owner message %q)", id)
		return nil
	}
	if readErr := rows.Err(); readErr != nil {
		return fmt.Errorf("search owner messages: %w", readErr)
	}
	return denied
}

// A pending attention row is the durable queue. Its generation fences interrupted
// preparations against retries and replacement Plans, including after restart.
const (
	DeliveryPreparing         = "preparing"
	DeliveryPreparationFailed = "preparation_failed"
)

// DeliveryStart identifies a durable request to activate an accepted Plan.
type DeliveryStart struct {
	Contract   string
	Generation int64
	Plan       int64
}

// DeliveryStartWake coalesces notifications after a committed start or retry.
func (s *Store) DeliveryStartWake() <-chan struct{} { return s.deliveryWake }

// PendingDeliveryStarts lists all work to recover, even without an in-memory wake.
func (s *Store) PendingDeliveryStarts(ctx context.Context) (jobs []DeliveryStart, err error) {
	rows, err := s.read.QueryContext(
		ctx,
		"SELECT contract,generation,(SELECT MAX(revision) FROM delivery_plans p WHERE p.contract=delivery_attention.contract) FROM delivery_attention WHERE state=$1 ORDER BY at,contract",
		DeliveryPreparing,
	)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var j DeliveryStart
		if scanErr := rows.Scan(&j.Contract, &j.Generation, &j.Plan); scanErr != nil {
			return nil, fmt.Errorf("scan delivery start: %w", scanErr)
		}
		jobs = append(jobs, j)
	}
	if readErr := rows.Err(); readErr != nil {
		return nil, fmt.Errorf("list delivery starts: %w", readErr)
	}
	return jobs, nil
}

func readDeliveryStart(ctx context.Context, db sqlcgen.DBTX, record *v1.DeliveryRecord) error {
	if record.GetState() != deliveryRunning {
		return nil
	}
	var state, words string
	err := db.QueryRowContext(ctx, `SELECT state,words FROM delivery_attention WHERE contract=$1 AND state IN ($2,$3)
 AND $4=(SELECT MAX(revision) FROM delivery_plans WHERE contract=$5)`, record.Contract, DeliveryPreparing, DeliveryPreparationFailed, record.GetPlan().GetRevision(), record.Contract).Scan(&state, &words)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read preparation state: %w", err)
	}
	record.State = state
	record.Judgment = words
	return nil
}

func queueDeliveryStart(ctx context.Context, db sqlcgen.DBTX, contract string, at time.Time) error {
	return setDeliveryAttention(
		ctx,
		sqlcgen.New(db),
		sqlcgen.SetDeliveryAttentionParams{Contract: contract, State: DeliveryPreparing, At: at.Unix()},
	)
}

// FinishDeliveryStart installs all prepared executions together, or records the
// failure separately from the already committed acceptance. A stale worker is inert.
func (s *Store) FinishDeliveryStart(
	ctx context.Context,
	job DeliveryStart,
	rows []ChangeRow,
	failure error,
	at time.Time,
) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		var generation int64
		err := db.QueryRowContext(ctx, "SELECT generation FROM delivery_attention WHERE contract=$1 AND state=$2 AND $3=(SELECT MAX(revision) FROM delivery_plans p WHERE p.contract=delivery_attention.contract)", job.Contract, DeliveryPreparing, job.Plan).
			Scan(&generation)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("check start generation: %w", err)
		}
		if generation != job.Generation {
			return nil
		}
		next := sqlcgen.SetDeliveryAttentionParams{Contract: job.Contract, State: deliveryRunning, At: at.Unix()}
		if failure != nil {
			next.State = DeliveryPreparationFailed
			next.Words = fmt.Sprintf(
				"Accepted %s. Preparation failed: %s. Read plan_get. Correct the cause and use plan_decide retry_start or replace the Plan.",
				job.Contract,
				failure,
			)
		} else {
			current, readErr := readDelivery(ctx, db, &v1.DeliveryGetRequest{Contract: job.Contract})
			if readErr != nil {
				return readErr
			}
			if authErr := checkDeliveryAuthority(ctx, db, current, MakerOwner, "", rows); authErr != nil {
				return authErr
			}
			plan := current.GetPlan()
			// All Changes are new on first activation, including a replacement for a failed start.
			revision := executionRevision{plan: plan.GetRevision(), at: at}
			if startErr := activateExecutions(ctx, db, nil, plan, rows, revision); startErr != nil {
				return startErr
			}
		}
		return setDeliveryAttention(ctx, sqlcgen.New(db), next)
	})
}

// CheckBlueprintBegin checks the full quote before the host retains the approved files.
// Check a copy because only the committing transaction should annotate the reason.
func (s *Store) CheckBlueprintBegin(
	ctx context.Context,
	current *v1.DeliveryRecord,
	req *v1.DeliveryDecideRequest,
	session string,
) error {
	agreement, err := decodeEpicContract(current.GetBody())
	if err != nil || len(agreement.GetBlueprints()) == 0 {
		return err
	}
	return checkBeginMessage(ctx, s.read, current, proto.CloneOf(req), session)
}
