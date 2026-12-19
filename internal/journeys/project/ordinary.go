package project

import "strings"

// OrdinaryFiles moves test-first capture into the engineering assignment. Both
// declarations retain the released claim and the separate named-test recipe.
// The control retains the original stage-by-stage commissioning policy.
func OrdinaryFiles() map[string]string {
	files := Files()
	// One mandatory package check, owned by integration on the exact candidate.
	files[".orrery/project.toml"] = strings.Replace(projectTOML, "[gates.check]", `[gates.check]
always = true
cores = 3
memory = "768M"`, 1)
	files[".orrery/proofs.toml"] = strings.Replace(proofsTOML, `phases=["claim","red","green"]`, `phases=["claim"]`, 1)
	files[".orrery/proof-stages.toml"] = ordinaryStages
	files[".orrery/workflows/epic.yaml"] = ordinaryWorkflow
	return files
}

const ordinaryStages = `version = 1

[[bindings]]
stage = "release"
scope = {required=true, phases=["check","claim"]}

[[bindings]]
stage = "fulfillment"
scope = {required=true, phases=["check","claim"]}
`

// Pin the workflow in the base repository before the owner sees the proposal.
// The engineer takes the baseline. The independent review is due on the
// combined release candidate before the first publication effect.
const ordinaryWorkflow = `name: epic
nodes:
  - id: cost
    kind: cost
    at: base
  - id: plan
    kind: plan
    body:
      - id: build
        kind: build
      - id: integrate
        kind: integrate
  - id: review
    kind: review
  - id: correct
    loop:
      until: closure.passed
      spent: continue
    body:
      - id: fix
        kind: plan
        body:
          - id: rebuild
            kind: build
          - id: reintegrate
            kind: integrate
      - id: closure
        kind: closure
  - id: conclude
    kind: conclude
  - id: release
    kind: release
`
