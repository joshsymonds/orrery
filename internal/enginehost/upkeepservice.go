package enginehost

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// upkeepUnavailableMessage is the message every Upkeep RPC is refused with when there is no store.
const upkeepUnavailableMessage = "upkeep authorization unavailable"

// upkeepSessionRefusal is the reason a grant or a revoke is refused with when its caller resolves to a session. Only
// the owner grants and revokes upkeep, and the owner acts from a terminal or through serve.
const upkeepSessionRefusal = "the owner grants and revokes upkeep authorization; run orrery upkeep from your own " +
	"terminal or use serve's upkeep control"

// UpkeepStore is the set of upkeep authorization operations the Upkeep service answers with. *store.Store satisfies it.
type UpkeepStore interface {
	CallerSession(ctx context.Context, caller store.EpicCaller) (string, bool, error)
	Epic(ctx context.Context, id string) (store.EpicRow, error)
	GrantUpkeep(ctx context.Context, repository, words string, at time.Time) (store.UpkeepAuthorization, error)
	RevokeUpkeep(ctx context.Context, repository, words string, at time.Time) (store.UpkeepAuthorization, error)
	UpkeepAuthorizations(ctx context.Context) ([]store.UpkeepAuthorization, error)
}

// upkeepService implements the Upkeep RPCs over upkeep. A nil upkeep answers every RPC as unavailable. now is the clock
// a grant or a revoke is made at.
type upkeepService struct {
	enginev1connect.UnimplementedUpkeepHandler
	upkeep UpkeepStore
	now    func() time.Time
}

// ready returns the refusal every Upkeep RPC gets when there is no store.
func (s *upkeepService) ready() error {
	if s.upkeep == nil {
		return refuseEpic(connect.CodeUnavailable, upkeepUnavailableMessage)
	}
	return nil
}

// ownerRefusal returns the refusal a grant or a revoke gets from the caller header names: permission denied when the
// caller resolves to a session, and nil for the owner, who resolves to none. The caller resolves as changeSession does.
func (s *upkeepService) ownerRefusal(ctx context.Context, header http.Header) error {
	caller, _ := epicCallerOf(header)
	_, ok, err := s.upkeep.CallerSession(ctx, caller)
	if err != nil {
		return epicStoreError(err)
	}
	if ok {
		return refuseEpic(connect.CodePermissionDenied, upkeepSessionRefusal)
	}
	return nil
}

// GrantUpkeep stores the owner's standing upkeep authorization for the repository the request names, from the words the
// request gives, and returns it with the reply the owner reads. A caller that resolves to a session is refused, and the
// repository and the words must not be blank. A repository that holds a live grant is refused as a failed precondition
// that names the live grant.
func (s *upkeepService) GrantUpkeep(
	ctx context.Context,
	req *connect.Request[v1.GrantUpkeepRequest],
) (*connect.Response[v1.GrantUpkeepResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.ownerRefusal(ctx, req.Header()); err != nil {
		return nil, err
	}
	repository, err := upkeepRepository(req.Msg.GetRepository())
	if err != nil {
		return nil, err
	}
	words := req.Msg.GetWords()
	if isBlank(words) {
		return nil, refuseBlank("words")
	}
	granted, err := s.upkeep.GrantUpkeep(ctx, repository, words, s.now())
	if errors.Is(err, store.ErrUpkeepGranted) {
		return nil, refuseEpic(connect.CodeFailedPrecondition, err.Error())
	}
	if err != nil {
		return nil, epicStoreError(err)
	}
	authorization, err := s.upkeepMessage(ctx, granted)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.GrantUpkeepResponse{
		Authorization: authorization,
		Reply:         upkeepGrantReply(repository),
	}), nil
}

// RevokeUpkeep ends the repository's live upkeep authorization with the words the request gives, and returns it with
// the upkeep epics still live and the reply the owner reads. A caller that resolves to a session is refused, and a
// repository with no live grant is refused as not found.
func (s *upkeepService) RevokeUpkeep(
	ctx context.Context,
	req *connect.Request[v1.RevokeUpkeepRequest],
) (*connect.Response[v1.RevokeUpkeepResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.ownerRefusal(ctx, req.Header()); err != nil {
		return nil, err
	}
	repository, err := upkeepRepository(req.Msg.GetRepository())
	if err != nil {
		return nil, err
	}
	revoked, err := s.upkeep.RevokeUpkeep(ctx, repository, req.Msg.GetWords(), s.now())
	if errors.Is(err, store.ErrNoUpkeepAuthorization) {
		return nil, refuseEpic(connect.CodeNotFound, err.Error())
	}
	if err != nil {
		return nil, epicStoreError(err)
	}
	authorization, err := s.upkeepMessage(ctx, revoked)
	if err != nil {
		return nil, err
	}
	live := make([]string, 0, len(revoked.Epics))
	for _, epic := range revoked.Epics {
		live = append(live, epic.Epic)
	}
	return connect.NewResponse(&v1.RevokeUpkeepResponse{
		Authorization: authorization,
		LiveEpics:     live,
		Reply:         upkeepRevokeReply(repository, live),
	}), nil
}

// ListUpkeep returns every upkeep authorization, newest first, each with the upkeep epics it has made and each epic's
// current phase.
func (s *upkeepService) ListUpkeep(
	ctx context.Context,
	_ *connect.Request[v1.ListUpkeepRequest],
) (*connect.Response[v1.ListUpkeepResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	listed, err := s.upkeep.UpkeepAuthorizations(ctx)
	if err != nil {
		return nil, epicStoreError(err)
	}
	authorizations := make([]*v1.UpkeepAuthorization, 0, len(listed))
	for _, authorization := range listed {
		var message *v1.UpkeepAuthorization
		if message, err = s.upkeepMessage(ctx, authorization); err != nil {
			return nil, err
		}
		authorizations = append(authorizations, message)
	}
	return connect.NewResponse(&v1.ListUpkeepResponse{Authorizations: authorizations}), nil
}

// upkeepRepository returns repository cleaned to an absolute path, the path an authorization and its epics are kept
// under. A blank repository is refused.
func upkeepRepository(repository string) (string, error) {
	if isBlank(repository) {
		return "", refuseBlank("repository")
	}
	abs, err := filepath.Abs(repository)
	if err != nil {
		return "", epicStoreError(fmt.Errorf("repository %s: %w", repository, err))
	}
	return abs, nil
}

// upkeepMessage returns authorization as its message, with the current phase of each of its upkeep epics, read from the
// epics. A failed read is internal.
func (s *upkeepService) upkeepMessage(
	ctx context.Context,
	authorization store.UpkeepAuthorization,
) (*v1.UpkeepAuthorization, error) {
	epics := make([]*v1.UpkeepEpic, 0, len(authorization.Epics))
	for _, epic := range authorization.Epics {
		row, err := s.upkeep.Epic(ctx, epic.Epic)
		if err != nil {
			return nil, epicStoreError(fmt.Errorf("read upkeep epic %s: %w", epic.Epic, err))
		}
		epics = append(epics, &v1.UpkeepEpic{
			Epic:         epic.Epic,
			Phase:        row.Phase,
			Items:        epic.Items,
			Created:      upkeepUnix(epic.Created),
			Settled:      upkeepUnix(epic.Settled),
			SettledPhase: epic.SettledPhase,
		})
	}
	return &v1.UpkeepAuthorization{
		Id:          authorization.ID,
		Repository:  authorization.Repository,
		Words:       authorization.Words,
		Granted:     upkeepUnix(authorization.Granted),
		Revoked:     upkeepUnix(authorization.Revoked),
		RevokeWords: authorization.RevokeWords,
		Epics:       epics,
	}, nil
}

// upkeepUnix returns the unix seconds of t, or 0 when t is the zero time.
func upkeepUnix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// upkeepGrantReply is the text the owner reads after a grant of repository: what the grant covers, and that no question
// comes per batch.
func upkeepGrantReply(repository string) string {
	return fmt.Sprintf("upkeep granted for %s: the grant covers fixing the repository's open failure-ledger items and "+
		"releasing each fix by the repository's own release steps (.orrery/project.toml), with no further question per "+
		"batch.", repository)
}

// upkeepRevokeReply is the text the owner reads after a revoke of repository, which names the upkeep epics live: no new
// upkeep epic starts, and each live one runs on to its end as any accepted epic.
func upkeepRevokeReply(repository string, live []string) string {
	if len(live) == 0 {
		return fmt.Sprintf("upkeep revoked for %s: no new upkeep epic starts, and no upkeep epic is live.", repository)
	}
	return fmt.Sprintf("upkeep revoked for %s: no new upkeep epic starts. Live upkeep epics: %s. Each runs on to its "+
		"end as any accepted epic.", repository, strings.Join(live, ", "))
}
