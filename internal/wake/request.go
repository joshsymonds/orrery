// Package wake defines one-shot wake requests for the calling session.
package wake

// Request is the JSON argument of wake_when on the private Goals service.
// Mode and Outcome select results across both lists. A blocker, a time or
// a Design change can wake the caller independently of that selection.
type Request struct {
	ID           string   `json:"id"                     jsonschema:"Stable wake ID in this session. Retry unchanged."`
	Steps        []string `json:"steps,omitempty"        jsonschema:"Your step IDs."`
	Commands     []string `json:"commands,omitempty"     jsonschema:"Your run_command operation IDs."`
	Mode         string   `json:"mode,omitempty"         jsonschema:"Match any (default) or all selected results."`
	Outcome      string   `json:"outcome,omitempty"      jsonschema:"Match ended (default), success or blocked."`
	OrBlocked    bool     `json:"orBlocked,omitempty"    jsonschema:"Also wake on any blocked step."`
	At           string   `json:"at,omitempty"           jsonschema:"Wake at this RFC3339 time if still pending."`
	DesignID     string   `json:"designId,omitempty"     jsonschema:"Also wake on a relevant authorized Design change."`
	ReconsiderAt string   `json:"reconsiderAt,omitempty" jsonschema:"RFC3339 time to reconsider a Goal wait."`
}
