package delivery

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/brief"
	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/knowledge"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A comparison is a read of a checkout or frozen submission. Never prepare an
// environment, import work or manufacture a command manifest for this read.
type verificationTarget struct {
	subject                       *v1.Subject
	revision, tree, binding, host string
	changes                       string
	blueprints                    []string
	repo                          string
	inputs                        map[string]string
}

func (s *state) verificationView(
	ctx context.Context, i *v1.Invocation, r *v1.InspectRequest,
) (*connect.Response[v1.InspectResponse], error) {
	ownRelease := i.GetRole() == shipper && r.Id != "" && r.Id == i.Subject.Id
	if !s.authorized(i) || (i.Role != engineer && !ownRelease) {
		return nil, denied("compare from an active Engineer commission or the Shipper's own Candidate ID")
	}
	var report strings.Builder
	target, err := s.verificationTarget(ctx, i, r.Id, &report)
	if err != nil {
		return nil, err
	}
	attempts, receipts := s.verificationHistory(i)
	if r.Cursor < 0 || r.Cursor > int64(len(attempts)) {
		return nil, invalid("use the returned verification cursor")
	}
	target.describe(&report, s.Generation, attempts, receipts)
	var prior *v1.Candidate
	if r.Cursor == 0 {
		prior = s.earlierCandidate(i, target.subject)
	}
	cursor := target.writePage(ctx, &report, attempts, receipts, prior, r.Cursor)
	return connect.NewResponse(&v1.InspectResponse{Version: s.version, Cursor: cursor, Diff: report.String()}), nil
}

func (t verificationTarget) writePage(
	ctx context.Context, report *strings.Builder, attempts []*v1.CommandAttempt,
	receipts map[string]*v1.Observation, prior *v1.Candidate, cursor int64,
) int64 {
	// Count from the oldest end, so later appends do not repeat or skip rows.
	end := len(attempts)
	if cursor != 0 {
		end = int(cursor)
	}
	start := max(0, end-brief.VerificationPage)
	seen := map[string]bool{t.revision: true}
	if prior != nil {
		fmt.Fprintf(report, "Earlier Candidate %s %s generation %d, %s. %s\n",
			prior.Submission.Id, prior.Revision, prior.Generation, candidateOutcomes(prior, attempts, receipts),
			brief.Extract(t.paths(ctx, prior.Revision)))
		seen[prior.Revision] = true
	}
	writeRow := func(a *v1.CommandAttempt) {
		revision := a.Manifest.GetRevision()
		var paths string
		if receipts[a.Id] != nil && !seen[revision] {
			paths = t.paths(ctx, revision)
			seen[revision] = true
		}
		inputs := t.inputChanges(ctx, a.Manifest.GetInputs())
		report.WriteString(brief.VerificationRow(a, receipts[a.Id], t.delta(a), inputs, paths))
	}
	writeCandidatePreview(report, attempts[:start], cursor == 0, writeRow)
	report.WriteString("Attempt history, newest first\n")
	for _, a := range slices.Backward(attempts[start:end]) {
		writeRow(a)
	}
	if start > 0 {
		fmt.Fprintf(report, "%d older attempts. Repeat with cursor.\n", start)
	}
	return int64(start)
}

// A correction can clear Change.Candidate before the replacement is
// submitted. A frozen target keeps its own predecessor even after that.
func (s *state) earlierCandidate(i *v1.Invocation, target *v1.Subject) *v1.Candidate {
	if target.Kind == candidateKind {
		prior := s.candidate(target.Id).Previous
		if prior != "" && knowledge.CanRead(s.Design, i, subject(candidateKind, prior)) {
			return s.candidate(prior)
		}
		return nil
	}
	for _, k := range slices.Backward(s.Candidates) {
		if slices.Contains(k.Submission.Changes, target.Id) {
			return k
		}
	}
	return nil
}

// Count attempts, including failed predecessors of retries. A phase alone
// cannot supply an exit on the frozen revision.
func candidateOutcomes(k *v1.Candidate, attempts []*v1.CommandAttempt, receipts map[string]*v1.Observation) string {
	var successes, failures, incomplete int
	for _, a := range attempts {
		if a.Subject.GetKind() != candidateKind || a.Subject.Id != k.Submission.Id {
			continue
		}
		o := receipts[a.Id]
		switch {
		case o == nil || o.ExitCode == nil || o.Revision != k.Revision:
			incomplete++
		case a.Status.GetPhase() == passed && o.GetExitCode() == 0:
			successes++
		case a.Status.GetPhase() == failed && o.GetExitCode() > 0:
			failures++
		default:
			incomplete++
		}
	}
	if successes+failures+incomplete == 0 {
		return "no attempts"
	}
	return fmt.Sprintf("%d passed, %d failed, %d incomplete", successes, failures, incomplete)
}

// The first page previews Candidate rows beyond it. On every page the
// shortcut jumps over intervening captures in the same visible history.
func writeCandidatePreview(
	report *strings.Builder, older []*v1.CommandAttempt, first bool, writeRow func(*v1.CommandAttempt),
) {
	shown := 0
	for n, a := range slices.Backward(older) {
		if a.Subject.GetKind() != candidateKind {
			continue
		}
		if shown == 0 {
			fmt.Fprintf(report, "Next older Candidate attempt at cursor=%d.\n", n+1)
			if !first {
				return
			}
			report.WriteString("Candidate attempts beyond this page, newest first\n")
		}
		if shown == brief.VerificationPage {
			report.WriteString("More Candidate attempts in history.\n")
			return
		}
		writeRow(a)
		shown++
	}
}

func (s *state) verificationTarget(
	ctx context.Context, i *v1.Invocation, id string, report *strings.Builder,
) (verificationTarget, error) {
	t := verificationTarget{
		host:   s.controller.placementHost(s),
		repo:   s.agreement().Repository,
		inputs: make(map[string]string),
	}
	if i.Role == engineer {
		t.blueprints = s.change(i.Subject.Id).Commission.Blueprints
	}
	if id == "" {
		t.subject, t.binding = i.Subject, s.captureEnvironment(i)
		t.revision, t.changes = s.verificationHead(ctx, i)
		fmt.Fprintf(report, "Change %s workspace HEAD", i.Subject.Id)
	} else {
		t.subject = subject(candidateKind, id)
		k := s.candidate(id)
		if k == nil || !knowledge.CanRead(s.Design, i, t.subject) {
			return t, denied("select an accessible Candidate or omit id for your checkout")
		}
		t.revision, t.binding = k.Revision, s.Environment.GetVersion()
		if i.Role == shipper {
			for _, id := range k.Submission.Changes {
				t.blueprints = append(t.blueprints, s.change(id).GetCommission().GetBlueprints()...)
			}
			slices.Sort(t.blueprints)
			t.blueprints = slices.Compact(t.blueprints)
		}
		s.reviewSummary(report, k)
		fmt.Fprintf(report, "Candidate %s", id)
	}
	if t.revision != "" {
		t.tree = workspace.Object(ctx, t.repo, t.revision, "")
	}
	return t, nil
}

func (s *state) reviewSummary(report *strings.Builder, k *v1.Candidate) {
	if !s.current(k) {
		fmt.Fprintf(report, "Historical submission from generation %d. ", k.Generation)
	}
	review := s.lastReview(k)
	conclusion := "not started"
	if review != nil {
		conclusion = strings.ToLower(strings.TrimPrefix(review.Conclusion.String(), "CONCLUSION_"))
		if review.Conclusion == v1.Conclusion_CONCLUSION_UNSPECIFIED {
			conclusion = cmp.Or(review.Stage, "not concluded")
		}
	}
	fmt.Fprintf(report, "Independent Review %s. ", conclusion)
}

func (s *state) verificationHead(ctx context.Context, i *v1.Invocation) (string, string) {
	if !s.remote(i) {
		head, changes, err := workspace.HeadChanges(ctx, i.Workspace)
		if err != nil || len(changes) == 0 {
			return head, ""
		}
		paths, _ := capture.Mask(fmt.Sprintf("%q", changes))
		return head, brief.Extract(paths)
	}
	from, err := s.roleLocation(i)
	if err != nil {
		return "", ""
	}
	ctx, cancel := s.controller.steps.DeliveryContext(ctx, i.Host)
	defer cancel()
	head, dirty, err := roleHead(ctx, from)
	if err != nil {
		return "", ""
	}
	if dirty {
		return head, "in remote checkout"
	}
	return head, ""
}

// Only direct command subjects visible through attempt can contribute. A
// citation can grant access to an Observation without granting its manifest.
func (s *state) verificationHistory(i *v1.Invocation) ([]*v1.CommandAttempt, map[string]*v1.Observation) {
	observations := make(map[string]*v1.Observation)
	for _, o := range s.Observations {
		if o.Attempt == o.Id {
			observations[o.Id] = o
		}
	}
	canRead := knowledge.ReadableSubjects(s.Design, i)
	var attempts []*v1.CommandAttempt
	receipts := make(map[string]*v1.Observation)
	for _, a := range s.Attempts {
		if a.Origin == prepareRole || !canRead(a.Subject) {
			continue
		}
		attempts = append(attempts, a)
		o := observations[a.Observation]
		if o != nil && a.Ended != 0 && a.Id == o.Id && proto.Equal(a.Subject, o.Evidence.GetSubject()) &&
			o.Revision == a.Manifest.GetRevision() && o.Generation == a.Agreement {
			receipts[a.Id] = o
		}
	}
	return attempts, receipts
}

func (t verificationTarget) describe(
	report *strings.Builder, generation int64, attempts []*v1.CommandAttempt, receipts map[string]*v1.Observation,
) {
	fmt.Fprintf(report, " %s generation %d default host=%s binding=%s tree=%s\n",
		cmp.Or(t.revision, "unknown"), generation, t.host, cmp.Or(t.binding, "unset"), cmp.Or(t.tree, "unknown"))
	if t.revision == "" {
		report.WriteString("Checkout unavailable. Revision and local changes unverified.\n")
	} else if t.changes != "" {
		fmt.Fprintf(report, "Unverified uncommitted changes %s. Comparisons cover commits only.\n", t.changes)
	}
	var latest string
	tagged := make(map[string]bool)
	for _, a := range attempts {
		o := receipts[a.Id]
		if o == nil || o.ExitCode == nil || o.GetExitCode() < 0 || !t.sameTarget(a, generation) {
			continue
		}
		latest = a.Id
		for _, id := range a.Blueprints {
			tagged[id] = true
		}
	}
	if latest == "" {
		report.WriteString(
			"No completed command with an observed exit on this subject, generation, revision and binding.\n",
		)
	} else {
		fmt.Fprintf(
			report,
			"Most recent attempt with an exit on this subject, generation, revision and binding is %s. ",
			latest,
		)
	}
	missing := slices.DeleteFunc(slices.Clone(t.blueprints), func(id string) bool { return tagged[id] })
	if len(missing) != 0 {
		fmt.Fprintf(report, "No exit tagged for %s on this target. ", brief.Extract(strings.Join(missing, ", ")))
	}
	report.WriteString(
		"Inspect attempt by id for selection, output and manifest. Check assertions and merge interactions. " +
			"Matching bindings leave mutable tools and external inputs unverified. " +
			"Exit codes and Blueprint tags alone establish no coverage.\n",
	)
}

func (t verificationTarget) sameTarget(a *v1.CommandAttempt, generation int64) bool {
	return t.revision != "" && a.Manifest.GetRevision() == t.revision && a.Agreement == generation &&
		a.Manifest.GetEnvironment() == t.binding && proto.Equal(a.Subject, t.subject)
}

func (t verificationTarget) delta(a *v1.CommandAttempt) string {
	m := a.Manifest
	var facts []string
	switch revision := m.GetRevision(); {
	case a.Ended == 0 || m.GetIdentity() == "" && m.GetTree() == "":
		facts = append(facts, "requested revision "+cmp.Or(revision, "unknown"))
	case revision == "":
		facts = append(facts, "unknown revision")
	case revision == t.revision:
		facts = append(facts, "same revision")
	default:
		facts = append(facts, revision)
	}
	switch {
	case m.GetTree() == "" || t.tree == "":
		facts = append(facts, "tree unknown")
	case m.Tree == t.tree:
		facts = append(facts, "same tree")
	default:
		facts = append(facts, "tree changed")
	}
	if m.GetEnvironment() != t.binding {
		facts = append(facts, "binding changed from "+cmp.Or(m.GetEnvironment(), "unset"))
	}
	if a.Host != t.host {
		facts = append(facts, "host="+cmp.Or(a.Host, "unknown"))
	}
	if m.GetPlatform() != "" {
		facts = append(facts, "platform="+m.Platform)
	}
	if m.GetIdentity() == "" {
		facts = append(facts, "manifest identity unavailable")
	}
	return strings.Join(facts, ", ")
}

// Compare only the tracked objects named by this manifest. A missing object
// may also mean an unreachable commit, especially before a remote handoff.
func (t verificationTarget) inputChanges(ctx context.Context, inputs map[string]string) string {
	if len(inputs) == 0 {
		return "no tracked inputs recorded"
	}
	var changed, unknown []string
	for _, name := range slices.Sorted(maps.Keys(inputs)) {
		if _, ok := t.inputs[name]; !ok && t.tree != "" {
			t.inputs[name] = workspace.Object(ctx, t.repo, t.revision, name)
		}
		switch {
		case t.inputs[name] == "" || inputs[name] == "":
			unknown = append(unknown, name)
		case t.inputs[name] != inputs[name]:
			changed = append(changed, name)
		}
	}
	var facts []string
	if len(changed) > 0 {
		facts = append(facts, fmt.Sprintf("changed inputs %q", changed))
	}
	if len(unknown) > 0 {
		facts = append(facts, fmt.Sprintf("unresolved inputs %q", unknown))
	}
	text, _ := capture.Mask(strings.Join(facts, ", "))
	return text
}

func (t verificationTarget) paths(ctx context.Context, revision string) string {
	if revision == "" || t.revision == "" {
		return "changed paths unknown"
	}
	if revision == t.revision {
		return "same revision"
	}
	page, more, err := workspace.DiffPage(ctx, t.repo, revision, t.revision, "files", "", 0)
	if err != nil {
		return "changed paths unknown"
	}
	if more != 0 {
		page += "…"
	}
	if page == "" {
		return "no changed paths"
	}
	text, _ := capture.Mask(strings.ReplaceAll(strings.TrimSpace(page), "\n", ", "))
	return "changed paths " + strings.ReplaceAll(text, "\t", " ")
}
