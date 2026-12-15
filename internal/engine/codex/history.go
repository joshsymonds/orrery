package codex

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Older spools include turns in the thread reply. New resumes read just the
// user message receipts, including steers omitted from turn summaries.
type historyItem struct {
	Type     string `json:"type"`
	ClientID string `json:"clientId,omitempty"`
}

type historyTurn struct {
	Items []historyItem `json:"items"`
}

type historyEntry struct {
	Item historyItem `json:"item"`
}

type historyPage struct {
	Data       []historyEntry  `json:"data"`
	NextCursor json.RawMessage `json:"nextCursor"`
}

type historyScan struct {
	pending bool
	cursor  string
	seen    map[string]bool
}

// Thread requests run strictly in sequence on the same JSON-RPC id, which
// existing holders already forward. Each page has its own stable holder write
// id so a reattach can finish an interrupted scan without repeating a write.
func (d *Driver) requestHistory() error {
	params := object{threadParam: d.thread, "sortDirection": "desc", "limit": 32}
	if d.history.cursor != "" {
		params["cursor"] = d.history.cursor
	}
	key := fmt.Sprintf("codex:history:%d", len(d.history.seen))
	return d.rpc(key, threadID, "thread/items/list", params)
}

// Until setup returns, the controller cannot acknowledge spool bytes. Keep
// large historical tool results and conversation text out of that spool.
// Preserve the native page shape so the driver also reads unfiltered pages.
func compactHistory(result json.RawMessage) []byte {
	var page historyPage
	if json.Unmarshal(result, &page) != nil || page.NextCursor == nil {
		return append(encode(object{"id": threadID, "error": rpcError{Message: "invalid history page"}}), '\n')
	}
	kept := page.Data[:0]
	for _, entry := range page.Data {
		if entry.Item.Type == userMessage || entry.Item.Type == "" {
			kept = append(kept, entry)
		}
	}
	page.Data = kept
	response := struct {
		ID     string      `json:"id"`
		Result historyPage `json:"result"`
	}{threadID, page}
	return append(encode(response), '\n')
}

func (d *Driver) readHistory(msg envelope) error {
	if msg.Error != nil {
		return fmt.Errorf("codex: thread/items/list (%d): %s", msg.Error.Code, msg.Error.Message)
	}
	var page historyPage
	if err := json.Unmarshal(msg.Result, &page); err != nil {
		return fmt.Errorf("codex: history page: %w", err)
	}
	if page.Data == nil || page.NextCursor == nil {
		return errors.New("codex: incomplete history page")
	}
	for _, entry := range page.Data {
		if entry.Item.Type == "" {
			return errors.New("codex: missing history item type")
		}
		d.remember(entry.Item)
	}
	var cursor *string
	if json.Unmarshal(page.NextCursor, &cursor) != nil {
		return errors.New("codex: malformed history cursor")
	}
	if cursor == nil {
		d.history.pending = false
		return nil
	}
	if *cursor == "" || d.history.seen[*cursor] {
		return errors.New("codex: invalid or repeated history cursor")
	}
	if d.history.seen == nil {
		d.history.seen = make(map[string]bool)
	}
	d.history.seen[*cursor] = true
	d.history.cursor = *cursor
	return nil
}

func (d *Driver) remember(value historyItem) {
	if value.Type == userMessage && value.ClientID != "" {
		d.writeMu.Lock()
		d.written[value.ClientID] = true
		d.writeMu.Unlock()
	}
}
