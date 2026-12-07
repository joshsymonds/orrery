package runcost

import _ "embed"

// Role is the role text of the cost reviewer, which the engine runs as the inline agent's prompt, embedded from role.md.
//
//go:embed role.md
var Role string
