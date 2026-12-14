package main

import (
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// Request is supplied by the trusted caller, including the reviewed claim authority.
type Request struct {
	Version           uint32                   `json:"version"`
	Pin               proof.Pin                `json:"pin"`
	DeclarationSHA256 string                   `json:"declarationSha256"`
	Root              string                   `json:"root"`
	Artifacts         string                   `json:"artifacts"`
	Base              string                   `json:"base"`
	Candidate         string                   `json:"candidate"`
	Phase             string                   `json:"phase"`
	Expected          []Expected               `json:"expected"`
	Claims            []Claim                  `json:"claims"`
	Manifest          *v1.ProofRecord_Manifest `json:"manifest"`
	AttemptID         string                   `json:"attemptId"`
}

type Expected struct {
	Obligation string   `json:"obligation"`
	Member     string   `json:"member"`
	Witness    string   `json:"witness"`
	Packages   []string `json:"packages"`
	Tests      []string `json:"tests"`
}

type Claim struct {
	Agreement   *v1.ProofRecord_Agreement `json:"agreement"`
	Requirement string                    `json:"requirement"`
	Phase       string                    `json:"phase"`
	Argv        []string                  `json:"argv"`
	Evidence    []*v1.ProofRecord_Output  `json:"evidence"`
	Witnesses   []string                  `json:"witnesses"`
}

type Result struct {
	Version           uint32                      `json:"version"`
	DeclarationSHA256 string                      `json:"declarationSha256"`
	Phase             string                      `json:"phase"`
	Expected          []Expected                  `json:"expected"`
	Manifest          *v1.ProofRecord_Manifest    `json:"manifest"`
	Observation       *v1.ProofRecord_Observation `json:"observation"`
}

func unavailable(req Request, reason string) Result {
	obs := &v1.ProofRecord_Observation{
		AttemptId: req.AttemptID, ManifestId: req.Manifest.Digest, Integrity: v1.ProofRecord_OUTCOME_UNAVAILABLE,
		Coverage: &v1.ProofRecord_Coverage{Kind: req.Phase, Basis: req.Base, Gaps: []string{reason}},
	}
	for _, e := range req.Expected {
		obs.Members = append(
			obs.Members,
			&v1.ProofRecord_Member{Name: e.Member, Witness: e.Witness, State: obs.Integrity, Reason: reason},
		)
	}
	return Result{Manifest: req.Manifest, Expected: req.Expected, Observation: obs}
}
