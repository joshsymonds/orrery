// Package codex drives the native Codex app-server protocol over a held stdio process.
package codex

// Config identifies one conversation. Resume is a Codex thread ID, never an Orrery ID.
// Schema is the final answer schema for each ordinary turn. Instructions augment the native
// model instructions. Step selects the restricted tool surface. A nil Tools permits the role's
// default tools; an empty list permits none. DisallowedTools always takes precedence.
type Config struct {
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
