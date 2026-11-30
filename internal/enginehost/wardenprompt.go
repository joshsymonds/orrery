package enginehost

import (
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/node"
)

// WardenPromptInput is what WardenPrompt writes a warden step's prompt from. Board is the host's board as the step reads
// it, and Load is the host's load, with LoadErr saying why the load could not be read. Wake is the wake that started the
// step, and Last is what the warden's previous step decided, when it has one.
type WardenPromptInput struct {
	Board   grants.Board
	Load    node.Load
	LoadErr string
	Wake    grants.WardenWake
	Last    string
}

// WardenPrompt returns the prompt of one warden step, written from in.
func WardenPrompt(_ WardenPromptInput) string {
	return ""
}
