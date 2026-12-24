package session

import "encoding/json"

// Report is secondary evidence from Claude. Multiple content blocks can
// describe one message. A result can summarize several messages.
type Report struct {
	ID, UUID, Model, Parent, WriteID, Thread                           string
	Summary, Failed                                                    bool
	Input, Output, CacheRead, CacheWrite, Reasoning, DurationMS, APIMS *int64
	Supersedes                                                         []string
}

//nolint:tagliatelle // Claude stream-json uses snake_case.
type reportedCounts struct {
	Input   *int64 `json:"input_tokens"`
	Output  *int64 `json:"output_tokens"`
	Read    *int64 `json:"cache_read_input_tokens"`
	Write   *int64 `json:"cache_creation_input_tokens"`
	Details struct {
		Thinking *int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

// ClaudeReport extracts no content or error text.
func ClaudeReport(raw []byte) *Report {
	//nolint:tagliatelle // Claude stream-json uses snake_case.
	var v struct {
		Type    string `json:"type"`
		UUID    string `json:"uuid"`
		Thread  string `json:"session_id"`
		Parent  string `json:"parent_tool_use_id"`
		Message struct {
			ID    string         `json:"id"`
			Model string         `json:"model"`
			Usage reportedCounts `json:"usage"`
		} `json:"message"`
		Usage      reportedCounts `json:"usage"`
		Duration   *int64         `json:"duration_ms"`
		API        *int64         `json:"duration_api_ms"`
		Failed     bool           `json:"is_error"`
		Error      *string        `json:"error"`
		Answered   []string       `json:"user_message_uuids"`
		Supersedes []string       `json:"supersedes"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	u := v.Usage
	r := &Report{
		ID: v.UUID, UUID: v.UUID, Thread: v.Thread,
		Parent:     v.Parent,
		Failed:     v.Failed,
		DurationMS: v.Duration,
		APIMS:      v.API,
		Supersedes: v.Supersedes,
	}
	switch v.Type {
	case "result":
		r.Summary = true
	case roleAssistant:
		r.ID, r.Model, r.Failed = v.Message.ID, v.Message.Model, v.Error != nil
		u = v.Message.Usage
	default:
		return nil
	}
	if len(v.Answered) > 0 {
		r.WriteID = v.Answered[0]
	}
	r.Input, r.Output, r.CacheRead, r.CacheWrite = u.Input, u.Output, u.Read, u.Write
	if n := u.Details.Thinking; n != nil && u.Output != nil && *n >= 0 && *n <= *u.Output {
		r.Reasoning = n
	}
	return r
}

func (s *Session) observedReport(raw []byte, events []Event) *Report {
	if s.bridge || len(events) == 0 {
		return nil
	}
	switch events[0].(type) {
	case TurnEnded, Block, AssistantError:
		return ClaudeReport(raw)
	}
	return nil
}
