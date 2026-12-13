package codex

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

const (
	commandApproval    = "item/commandExecution/requestApproval"
	fileApproval       = "item/fileChange/requestApproval"
	permissionApproval = "item/permissions/requestApproval"
	questionMethod     = "item/tool/requestUserInput"
	elicitation        = "mcpServer/elicitation/request"
)

type request struct {
	id          json.RawMessage
	event       session.Request
	question    question
	permissions json.RawMessage
}

type question struct {
	ID      string `json:"id"`
	Secret  bool   `json:"isSecret"`
	Options []struct {
		Label string `json:"label"`
	} `json:"options"`
}

type requestParams struct {
	Thread      string          `json:"threadId"`
	Item        string          `json:"itemId"`
	Questions   []question      `json:"questions"`
	Permissions json.RawMessage `json:"permissions"`
	Server      string          `json:"serverName"`
	Mode        string          `json:"mode"`
	Schema      struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
	} `json:"requestedSchema"`
}

// Keep the original JSON id for the wire: a server asking under 42 does not
// accept a response to "42".
func requestID(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if raw[0] != '"' {
		return string(raw)
	}
	var id string
	if err := json.Unmarshal(raw, &id); err != nil {
		return ""
	}
	return id
}

func responseKey(id string) string {
	const maxWriteID = 256
	key := "response:" + id
	if len(key) > maxWriteID {
		return fmt.Sprintf("response:sha256:%x", sha256.Sum256([]byte(id)))
	}
	return key
}

func (d *Driver) receiveRequest(offset int64, msg envelope) ([]session.Event, error) {
	id := requestID(msg.ID)
	req := request{
		id: msg.ID,
		event: session.Request{
			RequestID: id,
			WriteID:   fmt.Sprintf("event:%d.0", offset),
			Subtype:   msg.Method,
			Input:     msg.Params,
			Kind:      session.RequestOther,
		},
	}
	var params requestParams
	valid := json.Unmarshal(msg.Params, &params) == nil && (d.thread == "" || params.Thread == d.thread)
	if valid {
		req.classify(params)
	}
	d.writeMu.Lock()
	req.event.Answered = d.written[responseKey(id)] || d.written[req.event.WriteID]
	d.writeMu.Unlock()
	if req.event.Answered {
		return []session.Event{req.event}, nil
	}
	if req.event.Kind != session.RequestOther {
		d.mu.Lock()
		d.requests[id] = req
		d.mu.Unlock()
		return []session.Event{req.event}, nil
	}
	// The step MCP surface is already restricted by the launcher. Accept only a
	// Codex-generated tool confirmation for that server, never a form or URL it sent.
	allow := valid && msg.Method == elicitation && params.approvable(msg.Params)
	req.event.Answered = allow
	req.event.Refused = !allow
	if !d.replaying {
		if err := d.write(req.event.WriteID, req.reply(allow, "")); err != nil {
			return nil, err
		}
	}
	return []session.Event{req.event}, nil
}

func (p requestParams) approvable(raw json.RawMessage) bool {
	if p.Server != "orrery" || p.Mode != "form" || p.Schema.Type != "object" || p.Schema.Properties == nil ||
		len(p.Schema.Properties) != 0 {
		return false
	}
	var fields map[string]json.RawMessage
	var meta map[string]json.RawMessage
	return json.Unmarshal(raw, &fields) == nil && json.Unmarshal(fields["_meta"], &meta) == nil &&
		string(meta["codex_approval_kind"]) == `"mcp_tool_call"` && string(meta["codex_requires_user_input"]) != "true"
}

func (req *request) classify(params requestParams) {
	req.event.ToolUseID = params.Item
	switch req.event.Subtype {
	case commandApproval:
		req.event.Kind = session.RequestPermission
		req.event.ToolName = commandExecution
	case fileApproval:
		req.event.Kind = session.RequestPermission
		req.event.ToolName = fileChange
	case permissionApproval:
		req.permissions = params.Permissions
		if len(req.permissions) > 0 && req.permissions[0] == '{' {
			req.event.Kind = session.RequestPermission
			req.event.ToolName = "permissions"
		}
	case questionMethod:
		if len(params.Questions) == 1 {
			req.question = params.Questions[0]
		}
		if req.question.ID != "" && !req.question.Secret && len(req.question.Options) > 0 {
			req.event.Kind = session.RequestQuestion
			req.event.ToolName = "requestUserInput"
		}
	}
}

func (req *request) reply(allow bool, answer string) object {
	decision := "decline"
	if allow {
		decision = "accept"
	}
	reply := object{"id": req.id}
	switch req.event.Subtype {
	case commandApproval, fileApproval:
		reply["result"] = object{"decision": decision}
	case permissionApproval:
		result := object{"permissions": object{}, "scope": "turn"}
		if allow {
			result["permissions"] = req.permissions
		}
		reply["result"] = result
	case questionMethod:
		answers := object{}
		if allow {
			answers[req.question.ID] = object{"answers": []string{answer}}
		}
		reply["result"] = object{"answers": answers}
	case elicitation:
		reply["result"] = object{"action": decision, "content": object{}}
	default:
		reply["error"] = object{"code": -32601, "message": "unsupported app-server request"}
	}
	return reply
}

func (d *Driver) resolved(id string) []session.Event {
	d.mu.Lock()
	defer d.mu.Unlock()
	req, ok := d.requests[id]
	if !ok {
		return nil
	}
	delete(d.requests, id)
	return []session.Event{session.RequestCancelled{RequestID: id, ToolUseID: req.event.ToolUseID}}
}

// AnswerQuestion accepts only an offered label from the recorded single question.
func (d *Driver) AnswerQuestion(id, answer string) error {
	return d.answer(id, responseKey(id), session.RequestQuestion, answer)
}

// Allow accepts only the native request as issued. Codex cannot rewrite a command on approval.
func (d *Driver) Allow(id string, input json.RawMessage) error {
	if len(input) > 0 {
		return errors.New("codex: an approval cannot change the requested input")
	}
	return d.answer(id, responseKey(id), session.RequestPermission, "")
}

// Deny declines a pending request without granting session-wide permissions.
func (d *Driver) Deny(id, _ string) error { return d.answer(id, responseKey(id), "", "") }

// DenyEvent carries the request event's write id so replay cannot answer it twice.
func (d *Driver) DenyEvent(req session.Request, _ string) error {
	return d.answer(req.RequestID, req.WriteID, "", "")
}

func (d *Driver) answer(id, key string, kind session.RequestKind, answer string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	req, ok := d.requests[id]
	if !ok {
		return session.ErrNoPendingRequest
	}
	if kind == session.RequestQuestion {
		if req.event.Kind != kind {
			return session.ErrNotQuestion
		}
		if !slices.ContainsFunc(req.question.Options, func(option struct {
			Label string `json:"label"`
		}) bool {
			return option.Label == answer
		}) {
			return session.ErrUnverifiedAnswer
		}
	}
	if kind == session.RequestPermission && req.event.Kind != kind {
		return errors.New("codex: request is not an approval")
	}
	if err := d.write(key, req.reply(kind != "", answer)); err != nil {
		return err
	}
	delete(d.requests, id)
	return nil
}
