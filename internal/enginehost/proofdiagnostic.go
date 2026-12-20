package enginehost

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/redact"
	"github.com/joshsymonds/orrery/internal/store"
)

// One gate log's read budget and one check tail's prompt budget cover the
// entire diagnosis. Keep the exact selector even when a preview cannot fit.
type proofDiagnostics struct {
	reader proof.Reader
	access proof.Access
	read   int64
	text   strings.Builder
}

func (d *proofDiagnostics) add(s string) {
	left := stepGateCheckTail - d.text.Len()
	if len(s) > left {
		for left > 0 && !utf8.RuneStart(s[left]) {
			left--
		}
		s = s[:left]
	}
	d.text.WriteString(s)
}

// Read through the proof catalog. It checks the observation link, scope,
// run, size and digest. A preview is never evidence of a passing command.
func (d *proofDiagnostics) preview(ctx context.Context, rec *proof.Record, out *v1.ProofRecord_Output) {
	d.add(fmt.Sprintf("\n  run %s %s %s", out.Run, out.Kind, out.Name))
	if d.text.Len() >= stepGateCheckTail || out.Integrity != proofIntact || out.Sha256 == "" ||
		out.GetSize() <= 0 || out.GetSize() > stepGateLogTail-d.read {
		return
	}
	d.read += out.GetSize()
	page, err := d.reader.ReadProofs(ctx, d.access, &v1.ProofsGetRequest{
		Version: proof.Version,
		Root:    &v1.ProofsGetRequest_Change{Change: rec.Scope.Change},
		Selector: &v1.ProofsGetRequest_Artifact{
			Artifact: &v1.ProofsGetRequest_ArtifactSelector{ObservationId: rec.Id, Output: out},
		},
	})
	if err != nil || int64(len(page.GetArtifact())) != out.GetSize() || !utf8.Valid(page.GetArtifact()) {
		d.add(" (preview unavailable)")
		return
	}
	text := strings.TrimSpace(redact.Text(string(page.Artifact)))
	if text == "" {
		return
	}
	if len(text)+1 > stepGateCheckTail-d.text.Len() {
		d.add(" (tail)")
	}
	d.add("\n")
	if left := stepGateCheckTail - d.text.Len(); left > 0 {
		d.add(checkTailBytes(text, left))
	}
}

func diagnosticStream(out *v1.ProofRecord_Output) bool {
	switch out.GetKind() {
	case proofLogKind, commandStderr:
		return out.Name == ""
	case proofArtifactKind:
		return out.Name == commandStdout || out.Name == commandStderr ||
			strings.HasSuffix(out.Name, "-stdout") || strings.HasSuffix(out.Name, "-stderr")
	}
	return false
}

func (d *proofDiagnostics) member(ctx context.Context, rec *proof.Record, m *v1.ProofRecord_Member) {
	if m == nil || m.GetState() == proofIntact || d.text.Len() >= stepGateCheckTail {
		return
	}
	d.add(fmt.Sprintf("\n%s %s (%s), proof_get observation %s", m.Name, m.State, redact.Text(m.Reason), rec.Id))
	// Later commands can fail after successful prerequisites. Read their
	// streams first, and never use another member's artifacts.
	outputs := m.Outputs
	// When the wrapper failed before it could write a member report, its
	// process logs are attributable only on a single-member attempt.
	obs := rec.GetObservation()
	if len(outputs) == 0 && len(obs.Members) == 1 {
		for _, out := range obs.Outputs {
			if out.GetKind() == proofLogKind || out.GetKind() == commandStderr {
				outputs = append(outputs, out)
			}
		}
	}
	for _, out := range slices.Backward(outputs) {
		if diagnosticStream(out) && out.GetSize() > 0 {
			d.preview(ctx, rec, out)
		}
	}
}

func (m ProofModel) recoveryDiagnostics(ctx context.Context, j proof.Judgment) string {
	recovery := j.Request.GetRequest().GetRecovery()
	d := proofDiagnostics{reader: m.Reader, access: m.Access}
	for _, rec := range j.Citations {
		obs := rec.GetObservation()
		if obs == nil || obs.AttemptId != recovery.AttemptId || !slices.Contains(recovery.ObservationIds, rec.Id) ||
			!proto.Equal(rec.Scope, j.Request.Scope) {
			continue
		}
		for _, member := range obs.Members {
			d.member(ctx, rec, member)
		}
	}
	return d.text.String()
}

// Read the same attached work as a resume, including completed attempts
// without a delivery row. No discovery, launch or new judgment occurs here.
func (req TaskProofRequest) gateDiagnostics(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	due []string,
	rows []proof.StageProgress,
) string {
	svc, ok := auth.Access.Authorizer.(*proofService)
	if !ok || svc == nil || svc.store == nil || req.Step == "" {
		return ""
	}
	access := ProofRunAccess(svc.store, req.Step)
	scope := &v1.ProofRecord_Scope{Change: req.Change, Repository: auth.Isolation, Candidate: req.Candidate}
	if err := svc.AuthorizeProofScope(ctx, access.Principal, scope); err != nil {
		return ""
	}
	held, err := svc.store.StageRunAuthoritiesFor(ctx, key, auth.Isolation)
	if err != nil {
		return ""
	}
	d := proofDiagnostics{reader: svc.store, access: access}
	failed := gateFailures(key, due, rows)
	runs := store.ProofRunStore{Ledger: svc.store}
	for _, a := range held {
		if d.text.Len() >= stepGateCheckTail || ctx.Err() != nil {
			break
		}
		if a.Access.Principal.ID != auth.Access.Principal.ID || a.Access.Stage != key {
			continue
		}
		a.Access = auth.Access
		a.Access.Stage = key
		work, readErr := runs.Recoverable(ctx, a)
		if readErr != nil {
			continue
		}
		for _, w := range work {
			req.gateReport(ctx, &d, w, failed)
		}
	}
	return d.text.String()
}

// Missing or refused delivery has no verdict to cite. For a negative
// verdict, show only what that receiver actually cited.
func gateFailures(key proof.StageKey, due []string, rows []proof.StageProgress) map[string][]string {
	failed := make(map[string][]string, len(due))
	for _, id := range due {
		failed[id] = nil
	}
	for _, row := range rows {
		if _, ok := failed[row.Obligation]; !ok || row.Key != key || !row.Resolved() {
			continue
		}
		execution, assertion := row.Verdicts.GetExecution(), row.Verdicts.GetAssertion()
		if row.Disposition == proof.Inapplicable ||
			execution.GetOutcome() == proofIntact && assertion.GetOutcome() == proofIntact {
			delete(failed, row.Obligation)
		} else {
			ids := slices.Concat(execution.GetObservationIds(), assertion.GetObservationIds())
			if len(ids) == 0 {
				delete(failed, row.Obligation)
			} else {
				failed[row.Obligation] = ids
			}
		}
	}
	return failed
}

func (req TaskProofRequest) gateReport(
	ctx context.Context,
	d *proofDiagnostics,
	work proof.RunWork,
	failed map[string][]string,
) {
	if work.Attempt == nil {
		return
	}
	members := req.diagnosticMembers(work.Owners, failed)
	for _, rec := range work.Observations {
		obs := rec.GetObservation()
		if obs == nil || obs.AttemptId != work.Attempt.AttemptId ||
			!proto.Equal(rec.Scope, work.Source.Inputs.Receiver.GetScope()) ||
			rec.Scope.GetChange() != req.Change ||
			rec.Scope.GetCandidate() != req.Candidate {
			continue
		}
		for _, member := range obs.Members {
			if ids, ok := members[member.GetName()]; ok && (ids == nil || slices.Contains(ids, rec.Id)) {
				d.member(ctx, rec, member)
			}
		}
	}
}

func (req TaskProofRequest) diagnosticMembers(
	owners []proof.Ownership,
	failed map[string][]string,
) map[string][]string {
	members := make(map[string][]string)
	for _, owner := range owners {
		c := owner.Receiver
		ids, ok := failed[c.GetObligation()]
		if !ok || req.matchConsumer(c) != nil {
			continue
		}
		member := owner.Expectation.GetExpectation().GetMember()
		if slices.Contains(owner.Members, member) {
			members[member] = ids
		}
	}
	return members
}
