package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/ratecard"
)

const outcomeRejected = "rejected"

type attemptWriter interface {
	Reject(context.Context, ledger.Attempt, string, string, string) error
	Dispatch(context.Context, int64, int64) error
}

func (g *Gateway) dispatch(ctx context.Context, w http.ResponseWriter) {
	c, wrapped := w.(*answerCapture)
	if !wrapped {
		return
	}
	c.attempt.DispatchMS = new(g.clock.Now().UnixMilli())
	if l, ok := g.ledger.(attemptWriter); ok && c.record != nil {
		if err := l.Dispatch(context.WithoutCancel(ctx), c.record.id, *c.attempt.DispatchMS); err != nil {
			g.logger.WarnContext(ctx, "ledger dispatch failed", "error", err)
		}
	}
}

func (g *Gateway) complete(ctx context.Context, c *answerCapture) {
	a := &c.attempt
	a.EndedMS = g.clock.Now().UnixMilli()
	a.Status = c.status
	c.canceled = ctx.Err() != nil
	writeCtx := context.WithoutCancel(ctx)
	if c.resolved {
		g.finishRecord(writeCtx, c.record, c)
		return
	}
	a.Outcome = outcomeRejected
	if c.canceled {
		a.Outcome = "canceled"
	}
	if l, ok := g.ledger.(attemptWriter); ok {
		if err := l.Reject(writeCtx, *a, c.model, c.effort, c.thread); err != nil {
			g.logger.WarnContext(ctx, "ledger rejection failed", "error", err)
		}
	}
}

func (c *answerCapture) route(res Resolution) {
	a := &c.attempt
	a.Billing = res.Seat.Billing
	switch res.Seat.AuthMode {
	case llmroutes.AuthForward:
		a.Provider = "anthropic"
		a.Billing = billingSubscription
	case llmroutes.AuthSigV4:
		a.Provider = "bedrock"
		a.Billing = "metered"
	default:
		if res.Seat.Model == ratecard.Astra {
			a.Provider = "codex"
		}
	}
}

// For a stream only a content block counts as output. A ping, transport
// envelope or usage placeholder does not. Scan each completed line once.
func (c *answerCapture) output() {
	if c.countTokens || c.attempt.FirstMS != nil || c.status != http.StatusOK || len(c.kept) == 0 {
		return
	}
	if !strings.Contains(strings.ToLower(c.Header().Get(headerContentType)), eventStreamType) {
		c.attempt.FirstMS = new(c.clock.Now().UnixMilli())
		return
	}
	for {
		end := bytes.IndexByte(c.kept[c.scanned:], '\n')
		if end < 0 {
			return
		}
		line := c.kept[c.cursor : c.scanned+end]
		c.scanned += end + 1
		c.cursor = c.scanned
		data, found := bytes.CutPrefix(line, []byte(sseDataPrefix))
		var event struct {
			Type string `json:"type"`
		}
		if found && json.Unmarshal(data, &event) == nil &&
			(event.Type == "content_block_delta" || event.Type == "content_block_start") {
			c.attempt.FirstMS = new(c.clock.Now().UnixMilli())
			return
		}
	}
}

func (c *answerCapture) classify(result answer, summary Summary) {
	a := &c.attempt
	u := result.usage
	a.MissingInput, a.MissingOutput = u.input == nil, u.output == nil
	a.MissingRead, a.MissingWrite = u.cacheRead == nil, u.cacheCreation == nil && u.cache5m == nil && u.cache1h == nil
	a.Usage = "missing"
	if summary.UsagePresent {
		a.Usage = "partial"
		if summary.Complete && !c.overflowed && result.usage.input != nil && result.usage.output != nil {
			a.Usage = "complete"
		}
	}
	if n := result.usage.reasoning; n != nil && *n <= summary.OutputTokens {
		a.Reasoning = n
	}
	c.classifyResponse(result)
	if c.countTokens && a.DispatchMS != nil {
		a.Kind = "count_tokens"
	}
}
func (c *answerCapture) classifyResponse(result answer) {
	a := &c.attempt
	a.Outcome = outcomeRejected
	if a.DispatchMS == nil {
		a.Failure = "preflight"
		if c.status == http.StatusUnauthorized || c.status == http.StatusForbidden {
			a.Failure = "auth"
		}
		return
	}
	a.Kind = "gateway"
	a.Outcome = "failed"
	switch {
	case c.canceled || c.disconnected:
		a.Outcome, a.Failure = "canceled", "cancel"
	case c.transport:
		a.Failure = "transport"
	case c.status == http.StatusTooManyRequests:
		a.Failure = "rate_limit"
	case c.status == http.StatusUnauthorized || c.status == http.StatusForbidden:
		a.Failure = "auth"
	case c.status < http.StatusOK || c.status >= http.StatusMultipleChoices:
		a.Failure = "http_status"
	case result.failed:
		a.Failure = "provider"
	case !result.complete || c.overflowed:
		a.Outcome, a.Failure = "incomplete", "stream"
	default:
		a.Outcome, a.Failure = "success", ""
	}
}
