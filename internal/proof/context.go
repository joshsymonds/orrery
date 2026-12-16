package proof

import (
	"context"
	"fmt"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// Priorities apply to staged decisions and the existing roles.
const Priorities = "Owner (2026-12-11) “Intelligence over deterministic decision making, with my priorities " +
	"explicitly provided.” “Creating epics in parallel with interfaces and structures first, and " +
	"then everything fanning out afterwards.” “Keeping prompts and context sizes small, with " +
	"querying tools if the model wants to dig in further.” Owner (2026-12-12) delegates recovery " +
	"and materiality judgment. Compare cumulative changes with the original agreement and " +
	"intervening decisions in plan_get. Record who decided and why. Return meaningful threats to " +
	"acceptance or major scope departures to the owner. Owner (2026-12-13) asks “Can we do " +
	"something about integration gates moving faster?” Relayed priority: preserve red, green and " +
	"combined regression safety. Explain the least costly sufficient evidence per obligation, " +
	"including failures, retries, changed inputs, independent controls and fresh runs. Names, " +
	"duration and prior success alone never establish equivalence. Count each physical attempt " +
	"once. Missing cost is unknown."

// ContextPageSize is the page size of every context read a judge makes. BuildContext pins the index with it, and a
// continuation token is bound to the page size it was issued for.
const ContextPageSize = 5

// PageRule tells a judge how to follow a page of a context read. A continuation is bound to the exact request that
// issued it, so the follow-up must repeat its root, section, focus, snapshot and page size.
func PageRule(change string) string {
	return fmt.Sprintf(
		"Send pageSize=%d with every context read, so each page holds %d entries. To follow a continuation, "+
			"send proof_get with change=%s, the same context (the section it was read from, such as "+
			"context=index or context=history), the same focus, the snapshot and pageSize=%d, and add only the "+
			"continuation. An omitted pageSize means 25 entries, not %d, and any other change makes the "+
			"continuation stale.",
		ContextPageSize, ContextPageSize, change, ContextPageSize, ContextPageSize,
	)
}

// Guide identifies the exact read route without granting access.
func Guide(change string) string {
	return Priorities + " For recorded proofs use proof_get with change=" + change + " and context=index. " +
		PageRule(change) + " Set context to claims, comparisons, dependencies, gates, coverage, " +
		"observations, history, applicability or invalidation at that snapshot. Use relatedKeys as recordId for exact detail. Check both bases, " +
		"resolutions, selection inputs, shared and unique obligations, and gaps such as build risks " +
		"outside configured gates. Separate pinned work from new decisions and the active task " +
		"version's primary slot 0 from each additional slot. Missing facts leave gaps."
}

// BuildContext pins a small first page for subsequent detail reads.
func BuildContext(
	ctx context.Context,
	reader Reader,
	access Access,
	role string,
	root *v1.ProofsGetRequest,
) (*RoleContext, error) {
	if root == nil || role == "" {
		return nil, ErrInvalid
	}
	query := proto.CloneOf(root)
	query.Selector = &v1.ProofsGetRequest_Context{Context: &v1.ProofsGetRequest_ContextSelector{Section: "index"}}
	query.Continuation = ""
	query.PageSize = ContextPageSize
	page, err := reader.ReadProofs(ctx, access, query)
	if err != nil {
		return nil, fmt.Errorf("proof index: %w", err)
	}
	if !ContextAnswered(query, page) || page.GetSnapshot() == "" {
		return nil, ErrUnavailable
	}
	query.Snapshot = page.Snapshot
	result := &RoleContext{Role: role, Priorities: Guide(query.GetChange()), Query: proto.CloneOf(query), Index: page}
	result.read = func(ctx context.Context, section, focus, continuation string) (*v1.ProofsGetResponse, error) {
		detail := proto.CloneOf(query)
		detail.Selector = &v1.ProofsGetRequest_Context{
			Context: &v1.ProofsGetRequest_ContextSelector{Section: section, Focus: focus},
		}
		detail.Continuation = continuation
		answer, readErr := reader.ReadProofs(ctx, access, detail)
		if readErr != nil {
			return nil, fmt.Errorf("proof detail: %w", readErr)
		}
		if !ContextAnswered(detail, answer) || answer.GetSnapshot() != query.Snapshot {
			return nil, ErrStale
		}
		return answer, nil
	}
	return result, nil
}

// Page lets a selector follow an index without accepting a caller, repository, or revision from it.
func (role *RoleContext) Page(ctx context.Context, section, focus, continuation string) (*v1.ProofsGetResponse, error) {
	if role == nil || role.read == nil {
		return nil, ErrUnavailable
	}
	return role.read(ctx, section, focus, continuation)
}
