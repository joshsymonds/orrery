package hostrelay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ClientRequest covers every body field plus the effect outside the body.
type ClientRequest struct {
	Work, GrantID string
	AfterStop     bool
}

// SelectClient separates stable work from the intent of this call.
func SelectClient(msg *v1.AcquireRequest, afterStop bool) (ClientRequest, error) {
	if msg == nil || msg.GetClientPid() < 1 || len(msg.GetCommand()) == 0 || (afterStop && msg.GetGrantId() == "") {
		return ClientRequest{}, fleet.ErrStaleRuling
	}
	work := proto.CloneOf(msg)
	work.GrantId = ""
	raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(work)
	if err != nil {
		return ClientRequest{}, fmt.Errorf("encode client work: %w", err)
	}
	digest := sha256.Sum256(raw)
	return ClientRequest{Work: hex.EncodeToString(digest[:]), GrantID: msg.GetGrantId(), AfterStop: afterStop}, nil
}

// ClientAssertion comes only from ConsumeClient on the authenticated relay.
// ConsumeClient must atomically consume the negotiated node's single-use
// assertion for this stream. Forwarded HTTP metadata cannot supply it.
type ClientAssertion struct {
	Connection, ID string
	Peer           fleet.ClientProcess
	Request        ClientRequest
}

// ConsumeClient redeems one assertion on the current authenticated stream.
type ConsumeClient func(context.Context) (ClientAssertion, error)
