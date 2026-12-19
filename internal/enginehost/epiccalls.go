package enginehost

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// EpicCallRecorder records a call of an epic by the session that made it. *store.Store satisfies it.
type EpicCallRecorder interface {
	RecordEpicCall(ctx context.Context, epic string, caller store.EpicCaller, call string, at time.Time) (bool, error)
}

// epicCallRetry is how long after the store refuses a call's record as busy the record is tried again.
const epicCallRetry = time.Second

// EpicCallInterceptor records each unary call of the Epics service that names an epic and returns without error, when
// its request carries caller headers. The caller is the session in protocol.HeaderSession, or else the pane that
// protocol.HeaderTmux and protocol.HeaderTmuxPane name; a request with neither records nothing. The call is "epic_"
// and the lowercased verb of its method, so CreateEpic records change_create. Each record takes now() as its time. A
// record the store refuses as busy is tried again epicCallRetry later, on the channel after returns, until it lands or
// the call's context ends, before the call answers: an change_create record is the only mark of the epic's creator, and
// nothing records it later. Any other record error is logged and the call's answer is returned unchanged. A nil after
// is time.After. Other services and streaming calls pass through.
func EpicCallInterceptor(
	rec EpicCallRecorder, now func() time.Time, after func(time.Duration) <-chan time.Time, logger *slog.Logger,
) connect.UnaryInterceptorFunc {
	if after == nil {
		after = time.After
	}
	return connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			res, err := next(ctx, req)
			if err != nil || req.Spec().IsClient {
				return res, err
			}
			epic := epicNamedBy(req.Any())
			caller, ok := epicCallerOf(req.Header())
			if epic == "" || !ok {
				return res, nil
			}
			call := epicCallName(req.Spec().Procedure)
			if recordErr := recordEpicCall(ctx, rec, after, epic, caller, call, now()); recordErr != nil {
				logger.ErrorContext(ctx, "record epic call", "epic", epic, "call", call, "error", recordErr)
			}
			return res, nil
		}
	})
}

// recordEpicCall records call of epic by caller at at, trying a record the store refuses as busy again epicCallRetry
// later, until it lands or ctx ends. It returns the error of the last try.
func recordEpicCall(
	ctx context.Context, rec EpicCallRecorder, after func(time.Duration) <-chan time.Time,
	epic string, caller store.EpicCaller, call string, at time.Time,
) error {
	for {
		_, err := rec.RecordEpicCall(ctx, epic, caller, call, at)
		if err == nil {
			return nil
		}
		if !store.Busy(err) || ctx.Err() != nil {
			return fmt.Errorf("record %s of epic %s: %w", call, epic, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("record %s of epic %s: %w", call, epic, err)
		case <-after(epicCallRetry):
		}
	}
}

// epicNamedBy returns the id of the epic msg names. It returns "" for a message that names none: ListEpics, FollowEpics
// and every message of another service.
func epicNamedBy(msg any) string {
	switch req := msg.(type) {
	case *v1.CreateEpicRequest:
		return req.GetId()
	case *v1.AnswerEpicRequest:
		return req.GetEpicId()
	case *v1.GetEpicRequest:
		return req.GetId()
	case *v1.PauseEpicRequest:
		return req.GetId()
	case *v1.ResumeEpicRequest:
		return req.GetId()
	case *v1.StopEpicRequest:
		return req.GetId()
	case *v1.RetryEpicRequest:
		return req.GetId()
	case *v1.KickEpicRequest:
		return req.GetId()
	case *v1.UpgradeProofEpicRequest:
		return req.GetId()
	case *v1.TakeMainEpicRequest:
		return req.GetId()
	case *v1.ShippingEpicRequest:
		return strings.TrimSpace(req.GetId())
	case *v1.ReleaseEpicRequest:
		return req.GetId()
	case *v1.CloseEpicRequest:
		return req.GetId()
	case *v1.AmendEvidenceRequest:
		return req.GetId()
	case *v1.EscalateEpicRequest:
		return req.GetId()
	}
	return ""
}

// CallerOf returns the caller header holds, as epicCallerOf does: a session or a pane, and false when it holds neither.
func CallerOf(header http.Header) (store.EpicCaller, bool) {
	return epicCallerOf(header)
}

// epicCallerOf returns the caller header holds, and false when it holds none. A session names itself. A pane names the
// tmux socket, the part of TMUX before its first comma, and its TMUX_PANE, as the server column of a pane row does, and
// the host that Orrery-Host names, as the host column of that row does.
func epicCallerOf(header http.Header) (store.EpicCaller, bool) {
	if session := header.Get(protocol.HeaderSession); session != "" {
		return store.EpicCaller{Session: session}, true
	}
	tmux, pane := header.Get(protocol.HeaderTmux), header.Get(protocol.HeaderTmuxPane)
	if tmux == "" || pane == "" {
		return store.EpicCaller{}, false
	}
	socket, _, _ := strings.Cut(tmux, ",")
	return store.EpicCaller{Server: "-S " + socket, Pane: pane, Host: header.Get(protocol.HeaderHost)}, true
}

// epicCallName returns the name a call of procedure records: "epic_" and the verb of its method in lower case, its
// words joined with "_", the verb being the method less its Epic or Evidence noun. So
// "/orrery.engine.v1.Epics/CreateEpic" records "change_create", "/orrery.engine.v1.Epics/AmendEvidence" records
// "change_amend" and "/orrery.engine.v1.Epics/TakeMainEpic" records "change_take_main", each the name of the tool that
// makes the call.
func epicCallName(procedure string) string {
	method := procedure[strings.LastIndex(procedure, "/")+1:]
	verb := strings.TrimSuffix(strings.TrimSuffix(method, "Epic"), "Evidence")
	var name strings.Builder
	name.WriteString("change")
	for _, letter := range verb {
		if unicode.IsUpper(letter) {
			name.WriteByte('_')
		}
		name.WriteRune(unicode.ToLower(letter))
	}
	return name.String()
}
