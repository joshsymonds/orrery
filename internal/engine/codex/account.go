package codex

import (
	"encoding/json"
	jsonwire "encoding/json/v2"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

const (
	// A normal client version is harmless on a host without the sanitizer. Only
	// the opted-in holder recognizes the offer and can issue an account RPC.
	metadataVersion = "1.0.0+quota.1"
	accountPrefix   = "orrery:account:"
	accountChanged  = "account/updated"
	limitUpdate     = "account/rateLimits/updated"
	tokenUpdate     = "thread/tokenUsage/updated"
)

var opaqueScope = regexp.MustCompile(`^quota:[0-9a-f]{64}$`)

func (msg envelope) quotaKey() session.QuotaKey {
	if opaqueScope.MatchString(msg.Scope) {
		return session.QuotaKey(msg.Scope)
	}
	return ""
}

// AccountMetadata lives only in a new native holder. Its stdout pump owns all
// state except the offer from the stdin writer. Stamp observations there, not
// in the controller: even a trimmed spool is self-contained, and reconnecting
// cannot cause a fresh lookup for old bytes.
type AccountMetadata struct {
	offered    atomic.Bool
	negotiated bool
	ready      bool
	generation uint64
	pending    string
	key        session.QuotaKey
}

func clientParams() object {
	return object{"clientInfo": object{"name": "orrery", "version": metadataVersion}}
}

// Initialize negotiates experimental response fields only for an opted-in
// client. Do not change any of the thread, tool or permission settings.
func (a *AccountMetadata) Initialize(frame []byte) []byte {
	var hello struct {
		ID     string `json:"id"`
		Method string `json:"method"`
		Params struct {
			Client struct {
				Version string `json:"version"`
			} `json:"clientInfo"`
		} `json:"params"`
	}
	if json.Unmarshal(frame, &hello) != nil || hello.Method != "initialize" ||
		hello.ID != initializeID || hello.Params.Client.Version != metadataVersion {
		return frame
	}
	a.offered.Store(true)
	params := clientParams()
	params["capabilities"] = object{"experimentalApi": true, "requestAttestation": false}
	return append(encode(rpcFrame(initializeID, "initialize", params)), '\n')
}

func (a *AccountMetadata) refresh() []byte {
	a.key = ""
	a.generation++
	a.pending = fmt.Sprintf("%s%d", accountPrefix, a.generation)
	return append(
		encode(rpcFrame(a.pending, "account/read", object{"refreshToken": false})),
		'\n',
	)
}

func isAccountMetadata(id, method string) bool {
	return strings.HasPrefix(id, accountPrefix) || strings.HasPrefix(method, "account/") && method != limitUpdate
}

func (msg envelope) isObservation() bool {
	return msg.Method == limitUpdate || msg.Method == tokenUpdate
}

// A notification or request must not smuggle a private reply alongside it.
func (msg envelope) mixedReply() bool {
	return msg.Method != "" && (msg.Result != nil || msg.Error != nil)
}

// Filter returns the only bytes allowed to reach the spool, and optionally a
// best-effort request for the holder to write. Never return decode errors: they
// can quote private input. A broken frame may itself be an invalidation.
func (a *AccountMetadata) Filter(frame []byte) (safe, request []byte) {
	var msg envelope
	// Strict decoding rejects duplicate fields and invalid Unicode. In particular
	// two conflicting IDs must not turn a private response into a public one.
	if jsonwire.Unmarshal(frame, &msg) != nil || msg.mixedReply() {
		a.key, a.pending = "", ""
		return nil, nil
	}
	id := requestID(msg.ID)
	success := msg.Error == nil && len(msg.Result) > 0 && msg.Result[0] == '{'
	switch {
	case isAccountMetadata(id, msg.Method):
		return a.accountFrame(id, msg)
	case msg.isObservation():
		return a.observation(msg), nil
	case msg.Method != "":
		return frame, nil
	case id == initializeID:
		a.negotiated = a.offered.Load() && success
		return frame, nil
	case id == threadID && success:
		return a.threadReply(frame, msg.Result)
	case controllerReply(id):
		return frame, nil
	default:
		// A response without a recognized ID could be a malformed account reply.
		return nil, nil
	}
}

func (a *AccountMetadata) threadReply(frame, result []byte) (safe, request []byte) {
	if a.ready {
		return compactHistory(result), nil
	}
	if !a.negotiated {
		return frame, nil
	}
	a.ready = true
	return frame, a.refresh()
}

func controllerReply(id string) bool {
	return id == threadID || strings.HasPrefix(id, "start:") ||
		strings.HasPrefix(id, "steer:") || strings.HasPrefix(id, "interrupt:")
}

func (a *AccountMetadata) accountFrame(id string, msg envelope) (safe, request []byte) {
	switch {
	case msg.Method == accountChanged && a.ready:
		return nil, a.refresh()
	case id != "" && id == a.pending:
		a.pending = ""
		if msg.Error == nil && msg.Method == "" {
			a.key = accountKey(msg.Result)
		}
	case msg.Method == "account/chatgptAuthTokens/refresh" && id != "":
		// Keep the controller's unsupported-request refusal, not the account hints.
		return append(encode(struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}{msg.ID, msg.Method}), '\n'), nil
	}
	return nil, nil
}

func accountKey(result json.RawMessage) session.QuotaKey {
	var reply struct {
		Account struct {
			Type string `json:"type"`
		} `json:"account"`
		User    string `json:"userId"`
		Routing struct {
			Workspace string `json:"chatgptAccountId"`
		} `json:"workspaceRouting"`
	}
	if jsonwire.Unmarshal(result, &reply) != nil || reply.Account.Type != "chatgpt" ||
		strings.TrimSpace(reply.User) == "" || strings.TrimSpace(reply.Routing.Workspace) == "" {
		return ""
	}
	return session.CodexQuotaKey(reply.User, reply.Routing.Workspace)
}

// Project only the fields consumed by report. In particular, do not forward
// subscription metadata, credit details, or an input-supplied scope stamp.
func (a *AccountMetadata) observation(msg envelope) []byte {
	var note notification
	if json.Unmarshal(msg.Params, &note) != nil {
		return nil
	}
	var params any
	if msg.Method == limitUpdate {
		params = struct {
			RateLimits rateLimits `json:"rateLimits"`
		}{note.RateLimits}
	} else {
		params = struct {
			Thread string     `json:"threadId"`
			Turn   string     `json:"turnId"`
			Usage  tokenUsage `json:"tokenUsage"`
		}{note.ThreadID, note.TurnID, note.TokenUsage}
	}
	return append(encode(struct {
		Method string           `json:"method"`
		Params any              `json:"params"`
		Scope  session.QuotaKey `json:"orreryQuota,omitempty"`
	}{msg.Method, params, a.key}), '\n')
}
