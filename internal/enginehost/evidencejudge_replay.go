//go:build proofreplay

package enginehost

import "github.com/joshsymonds/orrery/internal/store"

// ReplayEvidencePrompt renders a blind capture without file attachments.
func ReplayEvidencePrompt(run store.EvidenceRun) (string, error) {
	return judgePrompt(run, evidenceBlobs{})
}
