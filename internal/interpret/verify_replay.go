//go:build proofreplay

package interpret

// ReplayVerifyPrompt renders the verification role for a recorded candidate.
func ReplayVerifyPrompt(change, base, head string) (string, error) {
	return verifyPrompt(verifyFacts{change: change, base: base, head: head, what: "batch candidate"})
}
