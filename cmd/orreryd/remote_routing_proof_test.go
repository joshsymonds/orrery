package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

const routingRecipe = "routing-proof"

func writeRoutingProof(t *testing.T, dir string) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	writeRoutingFile(t, filepath.Join(dir, proof.DeclarationPath), fmt.Sprintf(`version = 1
[[recipes]]
id = "routing"
directory = "."
argv = [%[1]q, "routing-proof", "run"]
discovery = [{kind="routing", argv=[%[1]q, "routing-proof", "discover"], format="proofproject/v1", required=true}]
inputs = [{kind="selection",name="base",required=true},{kind="tree",name="candidate",required=true}]
members = [{id="routing-test",selector="test.sh"}]
[[obligations]]
id = "routing-test"
recipe = "routing"
scope = {required=true,phases=["check"]}
witnesses = [{id="routing-test",member="routing-test",assertion="The README records a routed build."}]
`, binary))
	writeRoutingFile(t, filepath.Join(dir, proof.StagePolicyPath), `version = 1
[[bindings]]
stage = "release"
scope = {required=true,phases=["check"]}
`)
}

// The loopback agent runs this small proofproject/v1 reporter in the test binary.
// Measure the checkout on both discovery and execution, then keep the actual test output.
func routingReport(mode string) error {
	var req proof.RecipeRequest
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		return err
	}
	if len(req.Expected) != 1 || req.Expected[0].Member != "routing-test" {
		return fmt.Errorf("unexpected routing proof %v", req.Expected)
	}
	git := exec.Command("git", "rev-parse", "HEAD", "HEAD^{tree}")
	git.Dir = req.Root
	data, err := git.Output()
	if err != nil {
		return err
	}
	head := strings.Fields(string(data))
	if len(head) != 2 || head[0] != req.Candidate {
		return proof.ErrStale
	}
	const passed = v1.ProofRecord_OUTCOME_SUCCEEDED
	input := func(name, value string) *v1.ProofRecord_Input {
		return &v1.ProofRecord_Input{
			Name:       name,
			Identity:   value,
			Sha256:     fmt.Sprintf("%x", sha256.Sum256([]byte(value))),
			State:      passed,
			Provenance: "routing fixture",
		}
	}
	m := req.Manifest
	want := m.Digest
	m.Tree = head[1]
	m.Coverage.Members = []string{req.Expected[0].Member}
	m.SelectionBases = []*v1.ProofRecord_Input{input("base", req.Base)}
	m.Sources = []*v1.ProofRecord_Input{input("candidate", req.Candidate)}
	m.Config = []*v1.ProofRecord_Input{input("declaration", req.DeclarationSHA256)}
	m.Toolchain = []*v1.ProofRecord_Input{input("reporter", runtime.Version())}
	m.Environment = []*v1.ProofRecord_Input{input("platform", runtime.GOOS+"/"+runtime.GOARCH)}
	m.Dependencies = []*v1.ProofRecord_Input{input("dependencies", "none")}
	m.External = []*v1.ProofRecord_Input{input("external", "none")}
	m.Digest, err = proof.ManifestDigest(m)
	if err != nil {
		return err
	}
	result := proof.RecipeResult{
		Version:           req.Version,
		Phase:             req.Phase,
		DeclarationSHA256: req.DeclarationSHA256,
		Manifest:          m,
		Expected:          req.Expected,
	}
	if mode == "run" {
		if want != m.Digest {
			return proof.ErrStale
		}
		check := exec.Command("sh", "test.sh")
		check.Dir = req.Root
		output, runErr := check.CombinedOutput()
		if runErr != nil {
			return fmt.Errorf("routing proof: %w: %s", runErr, output)
		}
		out := &v1.ProofRecord_Output{
			Run:       req.AttemptID,
			Name:      "routing.log",
			Kind:      "log",
			MediaType: "text/plain",
			Integrity: passed,
			Sha256:    fmt.Sprintf("%x", sha256.Sum256(output)),
			Size:      new(int64(len(output))),
		}
		if writeErr := os.WriteFile(filepath.Join(req.Artifacts, out.Name), output, 0600); writeErr != nil {
			return writeErr
		}
		result.Observation = &v1.ProofRecord_Observation{
			AttemptId:  req.AttemptID,
			ManifestId: m.Digest,
			Integrity:  passed,
			ExitCode:   new(int32),
			Coverage:   m.Coverage,
			Outputs:    []*v1.ProofRecord_Output{out},
			Members: []*v1.ProofRecord_Member{
				{
					Name:    req.Expected[0].Member,
					Witness: req.Expected[0].Witness,
					State:   passed,
					Outputs: []*v1.ProofRecord_Output{out},
					Reason:  string(output),
				},
			},
		}
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

// beginRoutingDelivery pins the declarations in the same commit as the test
// and gives release proof an accepted agreement and its Director.
func beginRoutingDelivery(t *testing.T, st *store.Store, row store.ChangeRow) {
	t.Helper()
	ctx := t.Context()
	source := activationRepository{t}
	pin, err := proof.Resolve(
		ctx,
		source,
		proof.ResolveRequest{Repository: row.Repository, Host: row.Host, Base: row.Base, Authority: "reviewed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	object, data, _, err := source.ReadProofBlob(ctx, row.Repository, row.Host, row.Base, proof.StagePolicyPath)
	if err != nil {
		t.Fatal(err)
	}
	row.ProofPin = pin
	row.ProofStages, err = proof.PinStages(pin, object, data)
	if err != nil {
		t.Fatal(err)
	}
	actor := "routing-director-" + row.Host
	design := "routing-design-" + row.Host
	contract := filepath.Dir(row.ID) + "/agreement"
	at := row.Created
	if err = st.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: actor, Dir: row.Repository, Host: row.Host, State: "idle"}},
		at,
	); err != nil {
		t.Fatal(err)
	}
	if err = st.CreateDesign(
		ctx,
		store.Design{ID: design, Title: row.Title, Conversation: actor, Created: at},
	); err != nil {
		t.Fatal(err)
	}
	item, err := json.Marshal(row.Requirements[0].Item)
	if err != nil {
		t.Fatal(err)
	}
	body := func(id string) string {
		return fmt.Sprintf(
			`{"id":%q,"title":%q,"repository":%q,"intent":%q,"requirements":[{"id":"R1","text":%q,"kind":%q,"evidence":%q,"item":%s}]}`,
			id,
			row.Title,
			row.Repository,
			row.Intent,
			row.Requirements[0].Text,
			row.Requirements[0].Kind,
			row.Requirements[0].Evidence,
			item,
		)
	}
	if err = st.ProposeContractInDesign(
		ctx,
		design,
		contract,
		store.ContractVersion{
			Title:      row.Title,
			Repository: row.Repository,
			Body:       body(contract),
			Writer:     actor,
			At:         at.Unix(),
		},
	); err != nil {
		t.Fatal(err)
	}
	change := &v1.DeliveryChange{
		Id:            row.ID,
		Title:         row.Title,
		Repository:    row.Repository,
		Base:          row.Base,
		Host:          row.Host,
		Workflow:      row.Workflow.Name,
		Target:        "main",
		Reason:        row.Intent,
		Owns:          []string{"R1"},
		Specification: body(row.ID),
	}
	open := func(context.Context, string, []string) (store.AcceptedOpen, error) { return store.AcceptedOpen{}, nil }
	plan, err := st.DecideDelivery(
		ctx,
		&v1.DeliveryDecideRequest{
			Contract: contract,
			Version:  1,
			Action:   "plan",
			Reason:   row.Intent,
			Proposed: &v1.DeliveryPlan{Changes: []*v1.DeliveryChange{change}},
		},
		"director",
		actor,
		at,
		nil,
		open,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.DecideDelivery(
		ctx,
		&v1.DeliveryDecideRequest{
			Contract: contract,
			Version:  1,
			Plan:     plan.Plan.Revision,
			Action:   "begin",
			Reason:   row.Intent,
		},
		"owner",
		"",
		at,
		[]store.ChangeRow{row},
		open,
	); err != nil {
		t.Fatal(err)
	}
}

// Keep the holder and fake Claude protocol. Only the routed writer, verifier
// and publisher need project-specific actions or structured returns.
func routingClaude(t *testing.T, root string) string {
	t.Helper()
	path := filepath.Join(root, "routing-claude")
	script := `#!/bin/sh
set -eu
fake=` + fmt.Sprintf("%q", eventWakeClaude(t)) + `
case " $* " in
 *" --agent implementer "*)
   if [ -f test.sh ] && [ ! -f fakeclaude.next ]; then
     echo routed > README
     git add README
   fi
   exec "$fake" "$@" ;;
 *" --agent release "*)
   git tag routed HEAD
   answer='{"status":"done","commit":"'$(git rev-parse HEAD)'","commits":[],"evidence":"JUDGERELEASED tag routed at HEAD"}' ;;
 *" --agent verifier "*)
   case "$*" in
     *'"challenges"'*)
       sh test.sh >/dev/null
       answer='{"status":"done","reason":"The routed build passes.","challenges":[
         {"source":"agreement","duty":"conformance","challenge":"Check R1","finding":"README is routed","blocking":false,"claims":[1]},
         {"source":"risk","duty":"performance","challenge":"Inspect the test","finding":"One file read","blocking":false,"claims":[1]},
         {"source":"risk","duty":"security","challenge":"Check data access","finding":"Only README","blocking":false,"claims":[1]},
         {"source":"before-after","duty":"assurance","challenge":"Compare receipts","finding":"Only candidate passes","blocking":false,"claims":[1]},
         {"source":"destination","duty":"release","challenge":"Check target","finding":"Private origin","blocking":false,"claims":[1]},
         {"source":"agreement","duty":"review","challenge":"Check the routed build","finding":"Test passes","blocking":false,"claims":[1]}],
         "claims":[{"index":1,"action":"SUCCEEDED","basis":"candidate test","reason":"README is routed","execution":"SUCCEEDED","assertion":"SUCCEEDED","executionReason":"test exited zero","assertionReason":"routed marker present","reviewUncertainties":[]}]}' ;;
     *'"observation"'*)
       answer='{"status":"done","action":"run","reason":"Measure the candidate","basis":"","observation":"","uncertainties":[],"separateSample":false}' ;;
     *) exit 1 ;;
   esac ;;
 *) exec "$fake" "$@" ;;
esac
echo READDONE > fakeclaude.next
answer=$(printf '%s' "$answer" | tr -d '\n')
"$fake" "$@" | sed -u 's|{"status":"done","summary":"fake done"}|'"$answer"'|'
`
	exectest.WriteFile(t, path, []byte(script), 0700)
	return path
}
