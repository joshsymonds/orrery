package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/ratecard"
	"github.com/joshsymonds/orrery/internal/store"
)

// answerCaptureBytes caps the answer one request keeps for its ledger row, at 16 MiB. A stream reports its usage at its
// end, so the answer is kept until it completes. The cap keeps one request from holding more than that, since many are
// served at once; the caller is sent the whole answer whatever the cap.
const answerCaptureBytes = 16 << 20

// ledgerRecord is one request's ledger row while the request is served: the id its Start returned, and the resolution
// its Finish is priced from. The record is nil when its Start failed, and then nothing is finished.
type ledgerRecord struct {
	ping bool
	id   int64
	res  Resolution
}

// placement is where one request is placed: the directory it resolves to, and the account that directory uses with the
// pin that holds it. The directory is the empty string when the request resolves to none. account is the account the
// request runs on, which is route's account unless a failover moved it, and reason is the failover's reason, which is
// empty when the request runs on its resolved account.
type placement struct {
	directory string
	route     accountroute.Resolution
	account   string
	reason    string
}

// startRecord writes the Start of a request, before the seat serves it. The request's account is the one recordedSource
// names, given the subscription account whose token sentAccount says the request is sent with. Its directory, the pin
// that held it, the account its directory resolved to and the failover reason are recorded as place says, except that a
// header pin, which is pin when it was honored, leaves the pinned_by column empty. The caller's own account, which
// metadata.user_id names, is recorded beside it, for the ledger to fall back on. A failed Start is logged with the
// request's seat and context, and returns nil, so that the request is served all the same.
func (g *Gateway) startRecord(
	ctx context.Context,
	header http.Header,
	body []byte,
	res Resolution,
	place placement,
	pin string,
	snap *store.RoutesSnapshot,
	attempt ledger.Attempt,
) *ledgerRecord {
	var pinnedBy string
	if pin == "" {
		pinnedBy = place.route.Pin
	}
	fields, _ := decodeObject(body)
	callerAccount, session := callerIdentity(fields)
	model, _ := decodeString(fields[fieldModel])
	sent := sentAccount(header, res, place, pin, snap)
	source := recordedSource(res.SeatID, sent, snap.Accounts)
	start := ledger.Start{
		Source:          source,
		Account:         source.StoredAccountID,
		CallerAccount:   callerAccount,
		Seat:            res.SeatID,
		Context:         res.Context.ID,
		RequestedModel:  model,
		ReasoningEffort: requestedEffort(fields),
		ClaudeSession:   session,
		Directory:       place.directory,
		PinnedBy:        pinnedBy,
		ResolvedAccount: place.route.Account,
		Reason:          place.reason,
		StartedAt:       time.UnixMilli(attempt.StartedMS).Unix(), Attempt: &attempt,
	}
	if observed := observeSubagent(header); observed != nil {
		start.AgentID = observed.AgentID
		start.AgentType = observed.AgentType
	}

	id, err := g.ledger.Start(ctx, start)
	if err != nil {
		g.logger.WarnContext(ctx, "ledger: start failed",
			slog.String("seat", res.SeatID), slog.String("context", res.Context.ID), slog.Any("error", err))

		return nil
	}

	return &ledgerRecord{id: id, res: res, ping: pin != "" && source.StoredKind == ledger.StoredSubscription}
}

// A quota reset, limit or transient failure says nothing about credential expiry.
// Only keep the classification, even when an authentication error echoes sensitive text.
func pingAccess(status int, body []byte) string {
	if status >= http.StatusOK && status < http.StatusMultipleChoices {
		return "active"
	}
	if status != http.StatusUnauthorized {
		return "unknown"
	}
	var reply struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &reply) == nil && reply.Error.Type == errorTypeAuthentication {
		message := strings.ToLower(reply.Error.Message)
		if reply.Error.Code == "token_expired" || strings.Contains(message, "token has expired") ||
			strings.Contains(message, "token expired") || strings.Contains(message, "expired token") {
			return "expired"
		}
	}
	return "rejected"
}

// sentAccount is the subscription account whose token a request is sent with, or the empty string when the request is
// sent with no account's token. A header pin, which is pin when it was honored, sends the token of the account it names.
// A forward seat that no header pin names sends the token of the account the request runs on, when that account has a
// token. An inject or sigv4 seat sends its own key, and a refused header pin sends nothing, so neither sends an account's
// token.
func sentAccount(header http.Header, res Resolution, place placement, pin string, snap *store.RoutesSnapshot) string {
	if pin != "" {
		return header.Get(accountPinHeader)
	}
	if res.Seat.AuthMode != llmroutes.AuthForward || len(header.Values(accountPinHeader)) > 0 {
		return ""
	}
	if place.account == "" || snap.AccountTokens[place.account] == "" {
		return ""
	}

	return place.account
}

// recordedSource binds the actual gateway seat to the local account at Start. This is the billed account
// whose seat served the request, else the subscription account whose token the request was sent with. It is the empty
// stored id when neither applies, and the ledger then records the caller's own account. A billed account the directory
// resolved to is not recorded for a request another seat served, since its spend belongs to the seat that served it.
func recordedSource(served, sent string, accounts map[string]store.AccountRouting) ledger.Attribution {
	source := ledger.Attribution{Kind: ledger.SourceGateway, Seat: served}
	for _, id := range slices.Sorted(maps.Keys(accounts)) {
		if acct := accounts[id]; acct.Kind == store.KindBilled && acct.Seat == served {
			source.StoredKind, source.StoredAccountID = ledger.StoredBilled, id
			return source
		}
	}

	if sent != "" {
		source.StoredKind, source.StoredAccountID = ledger.StoredSubscription, sent
	}
	return source
}

// finishRecord writes the Finish of the request a record was started for, once the seat has served its answer. The
// answer is the one the capture kept: its usage prices the request, and the headers the caller was sent report its
// claims. A failed Finish is logged with the request's seat and context. A nil record finishes nothing.
func (g *Gateway) finishRecord(ctx context.Context, rec *ledgerRecord, capture *answerCapture) {
	if rec == nil {
		return
	}

	if capture.overflowed {
		g.logger.WarnContext(ctx,
			"ledger: the answer is longer than the capture keeps, so its usage is read from the part kept",
			slog.String("seat", rec.res.SeatID), slog.String("context", rec.res.Context.ID))
	}

	result := readAnswer(capture.kept, capture.Header().Get(headerContentType))
	summary := summaryOf(result)
	capture.classify(result, summary)
	finish := ledger.Finish{
		CompletedAt: time.UnixMilli(capture.attempt.EndedMS).Unix(), Attempt: &capture.attempt,
		ResolvedModel:     summary.ResolvedModel,
		InputTokens:       summary.InputTokens,
		OutputTokens:      summary.OutputTokens,
		CacheReadTokens:   summary.CacheReadTokens,
		CacheWriteTokens:  summary.CacheWriteTokens,
		BilledCostNanoUSD: BilledCost(rec.res.Seat, rec.res.Seat.AuthMode == llmroutes.AuthForward, summary),
		Claims:            observedClaims(capture.Header(), capture.receivedAt),
	}
	if rec.ping {
		finish.PingAccess = pingAccess(capture.status, capture.kept)
	}
	if capture.countTokens || capture.status != http.StatusOK || capture.attempt.Usage == "complete" {
		setListCosts(&finish, summary)
	} else if capture.attempt.Billing != billingSubscription && capture.attempt.Billing != billingSelfHosted && summary.ProviderCostNanoUSD == nil {
		finish.BilledCostNanoUSD = nil
	}

	if err := g.ledger.Finish(ctx, rec.id, finish); err != nil {
		g.logger.WarnContext(ctx, "ledger: finish failed",
			slog.String("seat", rec.res.SeatID), slog.String("context", rec.res.Context.ID), slog.Any("error", err))
	}
}

// setListCosts prices a request in four token kinds at its resolved model's list rates. After finishRecord has
// excluded incomplete Codex usage, no usage costs zero. A missing rate leaves all five costs nil.
func setListCosts(finish *ledger.Finish, summary Summary) {
	cost, ok := ratecard.Price(summary.ResolvedModel, cardUsage(summary))
	if !summary.UsagePresent {
		cost, ok = ratecard.Cost{}, true
	}
	if !ok {
		return
	}

	finish.ListCostNanoUSD = new(cost.Total())
	finish.ListInputCostNanoUSD = new(cost.Input)
	finish.ListOutputCostNanoUSD = new(cost.Output)
	finish.ListCacheReadCostNanoUSD = new(cost.CacheRead)
	finish.ListCacheWriteCostNanoUSD = new(cost.CacheWrite)
}

// answerCapture is the ResponseWriter a seat answers a request through. It sends every byte on to the caller, and keeps
// the bytes the caller was sent, so that the answer's usage and claims can be read once it completes.
type answerCapture struct {
	countTokens                                 bool
	record                                      *ledgerRecord
	attempt                                     ledger.Attempt
	model, effort, thread                       string
	resolved, canceled, transport, disconnected bool
	cursor, scanned                             int
	http.ResponseWriter
	clock      Clock
	status     int
	receivedAt int64

	// kept is the answer's first bytes, up to answerCaptureBytes. overflowed reports that some of the answer was not
	// kept.
	kept       []byte
	overflowed bool
}

// WriteHeader anchors relative resets at header arrival, before a streamed turn can delay completion.
func (c *answerCapture) WriteHeader(status int) {
	c.status = status
	c.receivedAt = c.clock.Now().Unix()
	c.ResponseWriter.WriteHeader(status)
}

// Write sends chunk to the caller and keeps the bytes the caller was sent.
func (c *answerCapture) Write(chunk []byte) (int, error) {
	n, err := c.ResponseWriter.Write(chunk)
	c.keep(chunk[:n])
	c.output()
	c.scanned = len(c.kept)
	c.disconnected = err != nil
	if err != nil {
		return n, fmt.Errorf("send the answer to the caller: %w", err)
	}

	return n, nil
}

// Flush flushes the caller's writer when it can be flushed, so that a streamed answer reaches the caller as it is
// produced.
func (c *answerCapture) Flush() {
	if flusher, ok := c.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// keep appends chunk to the kept answer. It stops at answerCaptureBytes, and marks the capture overflowed when chunk
// does not fit.
func (c *answerCapture) keep(chunk []byte) {
	room := max(answerCaptureBytes-len(c.kept), 0)
	if len(chunk) > room {
		c.overflowed = true
		chunk = chunk[:room]
	}
	c.kept = append(c.kept, chunk...)
}

func (c *answerCapture) identify(body []byte) {
	fields, _ := decodeObject(body)
	_, c.thread = callerIdentity(fields)
	c.effort = requestedEffort(fields)
}
