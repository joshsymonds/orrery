package enginehost

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func activeConversation(ctx context.Context, st *store.Store, id string) (store.EngineRow, error) {
	row, err := st.EngineSession(ctx, id)
	if err != nil {
		return store.EngineRow{}, fmt.Errorf("read conversation: %w", err)
	}
	if row.Kind != store.KindEngine || !turnRunning(row) || row.Held || row.Host == "" {
		return store.EngineRow{}, errors.New("active conversation with a recorded host required")
	}
	return row, nil
}

// EstimateAccess resolves the current requester on every read, including page continuations.
func EstimateAccess(st *store.Store, now func() time.Time) SignalAccess {
	reader := estimateReader{store: st, now: now}
	rand.Read(reader.key[:])
	return SignalAccess{
		Estimates: reader.read,
		Resolve: func(ctx context.Context, caller store.EpicCaller) (SignalScope, error) {
			return estimateScope(ctx, st, caller)
		},
	}
}

func estimateScope(ctx context.Context, st *store.Store, caller store.EpicCaller) (SignalScope, error) {
	session := caller.Session
	if session == "" {
		id, ok, err := st.CallerSession(ctx, caller)
		if err != nil || !ok {
			return SignalScope{}, errors.New("unknown caller")
		}
		session = id
	}
	step, err := st.Step(ctx, session)
	if errors.Is(err, store.ErrNoStep) {
		row, lookupErr := activeConversation(ctx, st, session)
		if lookupErr != nil {
			return SignalScope{}, lookupErr
		}
		return SignalScope{Session: row.ID, Role: row.Kind, Project: "session:" + row.ID}, nil
	}
	if err != nil || step.End != "" {
		return SignalScope{}, errors.New("no active requester")
	}
	scope := SignalScope{Session: step.ID, Role: step.Agent, Project: "session:" + step.ID}
	if step.Epic != "" {
		epic, epicErr := st.Epic(ctx, step.Epic)
		if epicErr != nil {
			return SignalScope{}, fmt.Errorf("requester project: %w", epicErr)
		}
		scope.Project = epic.Repository
	}
	return scope, nil
}

type estimateReader struct {
	store *store.Store
	now   func() time.Time
	key   [32]byte
}

type estimatePage struct {
	cut, asOf, offset, total int64
	snapshot                 string
}

const selfEstimateScope = "self"

func estimateFilter(scope SignalScope, query *v1.RunEstimatesRequest) (store.EstimateFilter, error) {
	filter := store.EstimateFilter{
		Project:     scope.Project,
		Request:     query.Request,
		Grant:       query.Grant,
		Workload:    query.Workload,
		Environment: query.Environment,
	}
	if query.Project != "" && query.Project != scope.Project {
		return filter, refuseEpic(connect.CodePermissionDenied, "estimate scope denied")
	}
	switch query.Scope {
	case "", selfEstimateScope:
		filter.Requester = scope.Session
	case "project":
		if query.Workload == "" || query.Environment == "" || query.Request != "" || query.Grant != "" {
			return filter, refuseEpic(
				connect.CodePermissionDenied,
				"project comparison requires workload and environment only",
			)
		}
	default:
		return filter, refuseEpic(connect.CodeInvalidArgument, "scope must be self or project")
	}
	return filter, nil
}

func (r estimateReader) read(
	ctx context.Context,
	scope SignalScope,
	query *v1.RunEstimatesRequest,
) (*v1.RunEstimatesResponse, error) {
	if commandWindowRequested(query) {
		return commandWindow(ctx, r.store, scope, query)
	}
	const defaultRows, maxRows = 8, 50
	filter, err := estimateFilter(scope, query)
	if err != nil {
		return nil, err
	}
	limit := min(int64(query.Page.GetLimit()), maxRows)
	if limit == 0 {
		limit = defaultRows
	}
	block, err := aes.NewCipher(r.key[:])
	if err != nil {
		return nil, fmt.Errorf("estimate key: %w", err)
	}
	seal, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("estimate cursor: %w", err)
	}
	binding := signalIdentity(
		scope.Session,
		scope.Project,
		scope.Role,
		query.Scope,
		query.Project,
		query.Workload,
		query.Environment,
		query.Request,
		query.Grant,
	)
	page, err := r.page(ctx, query.Page, seal, binding)
	if err != nil {
		return nil, err
	}
	filter.Through, filter.Completed = page.cut, page.asOf
	pairs, total, err := r.store.EstimateRows(ctx, filter, page.offset, limit)
	if err != nil {
		return nil, fmt.Errorf("estimate page: %w", err)
	}
	if page.offset > 0 && total != page.total {
		return nil, refuseEpic(connect.CodeFailedPrecondition, "estimate snapshot changed")
	}
	for i, pair := range pairs {
		pairs[i] = fleet.PublicPair(pair, filter.Requester != "")
	}
	page.offset += int64(len(pairs))
	remaining := total - page.offset
	if remaining < 0 || total < 0 {
		return nil, refuseEpic(connect.CodeFailedPrecondition, "invalid estimate count")
	}
	result := &v1.SignalPageResult{
		Snapshot: page.snapshot,
		Total:    uint64(total),
		Omitted:  uint64(remaining),
		AsOfMs:   time.UnixMicro(page.asOf).UnixMilli(),
	}
	if result.Omitted > 0 {
		data := fmt.Appendf(nil, "%d %d %d %d", page.cut, page.asOf, page.offset, total)
		nonce := make([]byte, seal.NonceSize())
		rand.Read(nonce)
		result.NextCursor = base64.RawURLEncoding.EncodeToString(
			seal.Seal(nonce, nonce, data, []byte(binding+page.snapshot)),
		)
	}
	return &v1.RunEstimatesResponse{Page: result, Attempts: pairs}, nil
}

func (r estimateReader) page(
	ctx context.Context,
	input *v1.SignalPage,
	seal cipher.AEAD,
	binding string,
) (estimatePage, error) {
	if input.GetCursor() == "" && input.GetSnapshot() == "" {
		cut, err := r.store.EstimateCut(ctx)
		return estimatePage{cut: cut, asOf: r.now().UnixMicro(), snapshot: rand.Text()}, errors.Join(err)
	}
	stale := refuseEpic(connect.CodeFailedPrecondition, "stale estimate page; start again")
	page := estimatePage{snapshot: input.GetSnapshot()}
	encoded, err := base64.RawURLEncoding.DecodeString(input.GetCursor())
	if err != nil || len(encoded) < seal.NonceSize() {
		return page, stale
	}
	nonce, body := encoded[:seal.NonceSize()], encoded[seal.NonceSize():]
	data, err := seal.Open(nil, nonce, body, []byte(binding+page.snapshot))
	if err != nil {
		return page, stale
	}
	if _, err = fmt.Sscan(string(data), &page.cut, &page.asOf, &page.offset, &page.total); err != nil {
		return page, stale
	}
	return page, nil
}
