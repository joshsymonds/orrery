package enginehost

import (
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestProofCaptureSocket(t *testing.T) {
	t.Parallel()
	auth := proof.RunAuthority{Isolation: "repository"}
	work := proof.RunWork{Fence: proof.Fence{WorkID: "work", Generation: 1}}
	id := proofCaptureID(auth, work)
	root := "/home/abcdefghijk/.local/state/orrery/gates/holders"
	dir, err := holder.SessionDir(root, "evidence-"+id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = holder.SocketPath(dir); err != nil {
		t.Fatal(err)
	}
	legacy := "proof-" + signalIdentity(auth.Isolation, work.WorkID, "1")[:32]
	work.Attempt = &v1.ProofRecord_Attempt{Capture: legacy}
	if proofCaptureID(auth, work) != legacy {
		t.Fatal("lost legacy identity")
	}
	work.Attempt = nil
	work.Generation++
	if proofCaptureID(auth, work) == id {
		t.Fatal("reused generation")
	}
}
