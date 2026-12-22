package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// releaseSource is a lookup hint. It never replaces the complete ownership
// snapshot or gives a previous activation permission to write.
type releaseSource struct {
	digest string
	next   int64
	// Set only inside ReleaseSources while validating a prior activation
	// under the current transaction. This never authorizes a stage write.
	reading releaseRead
}

type releaseRead struct {
	activation  proof.Activation
	observation string
}

func (o *stageOwner) releaseInputs(
	candidate string, node sqlcgen.EpicNodeRun, batch []sqlcgen.EpicTask, runs []sqlcgen.EpicReleaseRun,
) error {
	// InputDigest is the complete release history. Omit only publication
	// receipts that left the head unchanged in this attempt. In particular,
	// a step that changes the tree and a later revert both remain visible.
	spec := o.spec
	spec.InputDigest = ""
	source := slices.DeleteFunc(slices.Clone(runs), func(r sqlcgen.EpicReleaseRun) bool {
		return r.Attempt == node.Attempt && r.Part == ReleasePartStep && r.Passed && r.Start == r.Head
	})
	data, err := json.Marshal([]any{spec, candidate, node, batch, source})
	if err != nil {
		return fmt.Errorf("release proof inputs: %w", err)
	}
	o.source.digest = proofHash(data)
	return nil
}

// ReleaseEvidence retains the original key and the inputs to remeasure before
// the verdict can be used at another publication step.
type ReleaseEvidence struct {
	Progress proof.StageProgress
	Inputs   proof.InputRequest
}

// ReleaseSources inspects earlier evidence under the current registered
// receiver. Never transfer a verdict between gates, attempts or candidates.
func (s *Store) ReleaseSources(
	ctx context.Context, auth proof.RunAuthority, key proof.StageKey,
) ([]ReleaseEvidence, error) {
	var out []ReleaseEvidence
	if key.Stage != releaseKind || auth.Fresh || auth.Independent || auth.FreshnessID != "" {
		return out, nil
	}
	err := s.stageTransaction(ctx, auth, key, nil, func(g *proofGraph) error {
		if !g.owner.release || g.owner.source.next <= 1 || g.owner.binding.Scope.Always ||
			!shareableBinding(g.owner.binding) ||
			auth.Isolation != g.owner.spec.Repository {
			return nil
		}
		keys, err := g.earlierReleaseKeys(ctx)
		if err != nil || len(keys) == 0 {
			return err
		}
		out, err = g.releaseEvidence(ctx, keys)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (g *proofGraph) earlierReleaseKeys(ctx context.Context) (keys []proof.StageKey, err error) {
	o := g.owner
	rows, err := g.tx.QueryContext(ctx, `SELECT activation_key, identity_json, retired_reason IS NOT NULL
 FROM proof_activations WHERE change_id=$1 AND candidate=$2
 AND convert_from(identity_json,'UTF8')::json->>'releaseSource'=$3
 AND (convert_from(identity_json,'UTF8')::json->>'releaseNext')::bigint < $4
 ORDER BY (convert_from(identity_json,'UTF8')::json->>'releaseNext')::bigint DESC`,
		o.spec.Change, o.spec.Candidate, o.source.digest, o.source.next)
	if err != nil {
		return nil, fmt.Errorf("list release sources: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var id string
		var data []byte
		var retired bool
		if err = rows.Scan(&id, &data, &retired); err != nil {
			return nil, fmt.Errorf("read release source: %w", err)
		}
		if retired {
			break
		}
		var stamp struct {
			InputDigest string `json:"inputDigest"`
		}
		if err = json.Unmarshal(data, &stamp); err != nil {
			return nil, fmt.Errorf("decode release source: %w", err)
		}
		spec := o.spec
		spec.InputDigest = stamp.InputDigest
		key := o.key
		key.Activation, err = proof.FreezeActivation(spec)
		if err != nil || key.Activation.Key() != id {
			return nil, proof.ErrIntegrity
		}
		keys = append(keys, key)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("release sources: %w", err)
	}
	return keys, nil
}

func (g *proofGraph) releaseEvidence(ctx context.Context, keys []proof.StageKey) ([]ReleaseEvidence, error) {
	ids := make([]string, 0, len(keys)+1)
	for _, key := range keys {
		ids = append(ids, key.Key())
	}
	current := g.owner.key.Key()
	rows, err := g.q.CurrentStageProgress(ctx, append(ids, current))
	if err != nil {
		return nil, proofLookupError(err)
	}
	progress, err := g.latestReleaseSources(current, keys, rows)
	if err != nil || len(progress) == 0 {
		return nil, err
	}
	eligible, err := g.completedReleaseRuns(ctx, ids)
	if err != nil {
		return nil, err
	}
	var out []ReleaseEvidence
	for _, p := range progress {
		g.owner.key, g.access.Stage = p.Key, p.Key
		g.owner.source.reading = releaseRead{activation: p.Key.Activation}
		source, readErr := g.releaseMeasurement(ctx, p, eligible)
		if readErr != nil {
			return nil, readErr
		}
		if source.Inputs.Requested != nil {
			out = append(out, source)
		}
	}
	return out, nil
}

// Inspect the newest attempt per obligation, including unsuccessful attempts.
// Any progress at the current cursor belongs to the live driver.
func (g *proofGraph) latestReleaseSources(
	current string, keys []proof.StageKey, rows []sqlcgen.ProofStageProgress,
) ([]proof.StageProgress, error) {
	seen := make(map[string]bool)
	for _, ob := range g.pin.Effective.Obligations {
		if ob.Scope.Fresh || ob.Scope.AfterRelease || ob.Scope.Always {
			seen[ob.ID] = true
		}
	}
	byKey := make(map[string][]sqlcgen.ProofStageProgress)
	for _, row := range rows {
		if row.StageKey == current {
			seen[row.Obligation] = true
		} else {
			byKey[row.StageKey] = append(byKey[row.StageKey], row)
		}
	}
	var out []proof.StageProgress
	for _, key := range keys {
		for _, row := range byKey[key.Key()] {
			if seen[row.Obligation] {
				continue
			}
			seen[row.Obligation] = true
			p := progressOf(key.Activation, row)
			if p.Key != key || row.ActivationKey != key.Activation.Key() {
				return nil, proof.ErrIntegrity
			}
			out = append(out, p)
		}
	}
	return out, nil
}

type releaseObservation struct {
	stage, observation string
}

// Use the isolation/stage index once for the binding, including groups with
// many assertions over a single observation.
func (g *proofGraph) completedReleaseRuns(
	ctx context.Context, stages []string,
) (eligible map[releaseObservation]bool, err error) {
	rows, err := g.tx.QueryContext(ctx, `SELECT r.reservation::json->>'stage', x.observation_id`+completedPriorRun+
		` AND COALESCE((r.reservation::json #>> '{stage}'),'') = ANY($1::text[])`, stages, g.owner.spec.Repository)
	if err != nil {
		return nil, fmt.Errorf("list completed release runs: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	eligible = make(map[releaseObservation]bool)
	for rows.Next() {
		var id releaseObservation
		if err = rows.Scan(&id.stage, &id.observation); err != nil {
			return nil, fmt.Errorf("read completed release run: %w", err)
		}
		eligible[id] = true
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("completed release runs: %w", err)
	}
	return eligible, nil
}

func (g *proofGraph) releaseMeasurement(
	ctx context.Context, p proof.StageProgress, eligible map[releaseObservation]bool,
) (ReleaseEvidence, error) {
	var none ReleaseEvidence
	if p.Disposition != proof.Settled && p.Disposition != proof.Inapplicable {
		return none, nil
	}
	if err := g.verifyProgress(ctx, &p); err != nil {
		// A receipt whose cited attempt was withdrawn carries nothing forward.
		if errors.Is(err, proof.ErrStale) || errors.Is(err, proof.ErrForbidden) || errors.Is(err, ErrStalePeerSource) {
			return none, nil
		}
		return none, err
	}
	if p.Exclusion != nil {
		in := proof.InputRequest{
			Receiver:  p.Exclusion.Request.GetRequest().Receiver,
			Requested: p.Exclusion.Manifest.GetManifest(),
		}
		return ReleaseEvidence{Progress: p, Inputs: in}, nil
	}
	if !successfulPrior(p.Verdicts) {
		return none, nil
	}
	result := g.nodes[p.ApplicationID].GetResult()
	obs := result.GetApplicability().GetObservationIds()
	if len(obs) != 1 {
		return none, nil
	}
	// verifyProgress must have traced borrowed credit to the exact
	// physical run. The ordinary batched lookup covers direct runs.
	if obs[0] == "" || !eligible[releaseObservation{p.Key.Key(), obs[0]}] &&
		g.owner.source.reading.observation != obs[0] {
		return none, nil
	}
	decision := g.nodes[result.DecisionId].GetDecision()
	app := g.nodes[decision.RequestRecordId].GetRequest().GetApplicability()
	record, err := g.fullManifest(ctx, app.ReceiverManifestId)
	if err != nil {
		return none, err
	}
	in := proof.InputRequest{Receiver: p.Verdicts.Receiver, Requested: record.GetManifest()}
	return ReleaseEvidence{Progress: p, Inputs: in}, nil
}
