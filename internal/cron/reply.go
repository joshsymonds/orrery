package cron

import "strings"

// RefusalPrefix distinguishes a refused cron call from a successful one.
// Both arrive as text in a successful RPC.
const RefusalPrefix = "Vada refused this call"

// Older MCP clients use this exact prefix to set IsError.
const wireRefusalPrefix = "orrery refused this call"

// WireReason keeps refusals recognizable to clients running across a daemon upgrade.
func WireReason(answer string) string {
	if detail, refused := strings.CutPrefix(answer, RefusalPrefix); refused {
		return wireRefusalPrefix + detail
	}
	return answer
}

// DisplayReason translates only the refusal marker. A job's prompt can contain
// either marker and must come through verbatim.
func DisplayReason(reason string) string {
	if detail, refused := strings.CutPrefix(reason, wireRefusalPrefix); refused {
		return RefusalPrefix + detail
	}
	return reason
}
