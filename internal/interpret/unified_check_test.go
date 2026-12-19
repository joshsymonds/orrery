package interpret

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type booklet struct{}

func (booklet) ReadProofBlob(context.Context, string, string, string, string) (string, []byte, bool, error) {
	return "blob", []byte(`version=1
[[recipes]]
id="book"
argv=["./tool","test"]
members=[{id="first",selector="index"},{id="last",selector="print"}]
[[obligations]]
id="regression"
recipe="book"
scope={phases=["print"],required=true}
witnesses=[{id="index",member="first",assertion="index complete"}]
[[obligations]]
id="solution"
recipe="book"
scope={phases=["print"],required=true}
witnesses=[{id="printed",member="last",assertion="book readable"}]
`), true, nil
}

func TestBoundCheckAdvance(t *testing.T) {
	t.Parallel()
	f, act := newComposition(t)
	repo := f.epic.Repository
	nodeWrite(t, repo, ".orrery/project.toml", `[gates.print]
argv=["./tool","test"]
limit=120
`)
	nodeGit(t, repo, "add", ".orrery/project.toml")
	nodeGit(t, repo, "commit", "-qm", "print")
	base := nodeGit(t, repo, "rev-parse", "HEAD")
	nodeGit(t, repo, "branch", "-f", nodeBranchName, base)
	nodeGit(t, repo, "commit", "--allow-empty", "-qm", "edition")
	head := nodeGit(t, repo, "rev-parse", "HEAD")
	f.epic.Host, f.epic.Phase, f.epic.Base, f.epic.StoredBase = "origin", "building", base, base
	f.epic.DoneGates = []string{"print"}
	ctx := t.Context()
	pin, err := proof.Resolve(
		ctx,
		booklet{},
		proof.ResolveRequest{Repository: repo, Base: base, Host: f.epic.Host, Authority: "reviewed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	f.epic.ProofPin = pin
	f.epic.ProofStages, err = proof.PinStages(pin, "policy", []byte(`version=1
[[bindings]]
stage="take_main"
checks=[{name="print",phase="print",argv=["./tool","test"],limit=120}]
scope={phases=["print"],required=true}
`))
	if err != nil {
		t.Fatal(err)
	}
	r := New(Config{Store: f, ProofStages: f, Hosts: hostexec.Map{"origin": hostexec.NewLocal()}})
	act.Run.Kind = kindTakeMain
	act.Path, act.Run.Path = "M1/take_main", "M1/take_main"
	act.Run.Revision, act.Run.RefsChecked = head, true
	act.Run.Result = fmt.Sprintf(
		`{"base":%q,"origin":%q,"merge":%q,"verification":{"turn":1,"step":"planner","deferred":"release"}}`,
		base, head, head,
	)
	for _, mode := range []string{"recovering", "waiting", "red", "omit", ""} {
		f.prepareErr = nil
		if mode == "recovering" {
			f.prepareErr = proof.ErrCheckRunning
		}
		f.mode = mode
		f.syncEnd = store.TakeMainEnd{}
		act.Run.Attempt++
		a := (kinds.TakeMain{}).Decide(kinds.Node{Run: act.Run}, kinds.Rows{Epic: f.epic})
		if a.Kind != kinds.ActAdvance {
			t.Fatalf("unexpected work: %+v", a)
		}
		if err = r.advanceTakeMain(ctx, f.epic, act, time.Time{}); err != nil {
			t.Fatal(err)
		}
		want, tip := outcomeFailed, base
		if mode == "waiting" || mode == "recovering" {
			want = ""
		}
		if mode == "" {
			want, tip = outcomePassed, head
		}
		if got := nodeGit(t, repo, "rev-parse", nodeBranchName); got != tip || f.syncEnd.Outcome != want {
			t.Fatalf("%s: tip=%s end=%+v", mode, got, f.syncEnd)
		}
	}
	if !strings.Contains(f.syncEnd.Output, "Project check print") {
		t.Fatal(f.syncEnd.Output)
	}
}
