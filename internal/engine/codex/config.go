// Package codex drives the native Codex app-server protocol over a held stdio process.
package codex

// SolDaybreak is an Orrery selector. Only the native model ID goes to Codex.
const (
	SolDaybreak = "gpt-6-sol+daybreak"
	SolModel    = "gpt-6-sol"
)

// Config identifies one conversation. Resume is a Codex thread ID, never an Orrery ID.
// Schema is the final answer schema for each ordinary turn. Instructions augment the native
// model instructions. Step selects the restricted tool surface. A nil Tools permits the role's
// default tools; an empty list permits none. DisallowedTools always takes precedence.
type Config struct {
	// ReconcileHistory checks for owner prompts carried from a previous process.
	ReconcileHistory bool
	// Drain reads the final spool of an exited holder. There is no server to finish setup or answer.
	Drain           bool
	Dir             string
	Resume          string
	Model           string
	Effort          string
	Instructions    string
	Schema          string
	Step            bool
	ReadOnly        bool
	Tools           []string
	DisallowedTools []string
}

// SandboxMode is the app-server and thread request setting. Writers need the
// host filesystem, including shared Git metadata outside their worktree.
func (c Config) SandboxMode() string {
	if c.ReadOnly {
		return "read-only"
	}
	return "danger-full-access"
}

// Thread replies and turn overrides use the tagged policy, not the CLI spelling.
func (c Config) sandboxType() string {
	if c.ReadOnly {
		return "readOnly"
	}
	return "dangerFullAccess"
}

// ApprovalPolicy keeps native permission prompts out of unattended turns.
const ApprovalPolicy = "never"

// nativeModel also seeds usage on readoption when the spool no longer contains the handshake.
func (c Config) nativeModel() string {
	if c.Model == SolDaybreak {
		return SolModel
	}
	return c.Model
}
