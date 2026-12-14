package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type reviewed []byte

func (b reviewed) ReadProofBlob(_ context.Context, _, _, _, path string) (string, []byte, bool, error) {
	if path != proof.DeclarationPath {
		return "", nil, false, fmt.Errorf("unexpected path %s", path)
	}
	return "blob", b, true, nil
}

func resolve(data reviewed) (*proof.Pin, error) {
	pin, err := proof.Resolve(
		context.Background(),
		data,
		proof.ResolveRequest{Repository: "orrery", Host: "local", Base: "reviewed", Authority: "test"},
	)
	if err != nil {
		return nil, fmt.Errorf("prepare: %w", err)
	}
	return pin, nil
}

func TestCoverageCatalog(t *testing.T) {
	data, err := os.ReadFile("../../" + proof.DeclarationPath)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := resolve(data)
	if err != nil {
		t.Fatal(err)
	}
	d := pin.Effective
	r := Request{
		Version:           1,
		Pin:               *pin,
		DeclarationSHA256: pin.SHA256,
		Root:              t.TempDir(),
		Artifacts:         t.TempDir(),
		Base:              "base",
		Candidate:         "head",
	}
	t.Run("reviewed_pin", func(t *testing.T) {
		if err := pin.Validate(); err != nil {
			t.Fatal(err)
		}
		req := forRecipe(r, d.Recipes[0])
		req.DeclarationSHA256 = "other"
		reject(t, req, d.Recipes[0].Discovery[0].Argv)
		req.DeclarationSHA256 = pin.SHA256
		req.Pin.Effective.Recipes = slices.Clone(d.Recipes)
		req.Pin.Effective.Recipes[0].Argv = []string{"other"}
		reject(t, req, d.Recipes[0].Discovery[0].Argv)
	})
	t.Run("distinct_scopes", func(t *testing.T) {
		phases := map[string]string{}
		for _, o := range d.Obligations {
			if !o.Scope.Required {
				t.Errorf("optional %s", o.ID)
			}
			phases[o.ID] = strings.Join(o.Scope.Phases, ",")
		}
		for phase, ids := range map[string]string{
			"check":                      "whole-race whole-lint coverage-floor coverage-profile whole-sockets whole-budget",
			"check-changed":              "selected-race selected-lint selected-sockets selected-budget scan-sockets scan-budget scan-TestHostSeam check-changed-test lint-moved-checkout-test",
			"check,check-changed":        "reap-test-tmux reap-test-holders fresh-schema android-untracked web-untracked web-tests web-page alert-check pin-check doc-cites proto-breaking sqlc-diff",
			"check-changed,shared-input": "assembleDebug lintDebug android-jvm-test",
			"claim,red,green":            "accepted-claim",
		} {
			for _, id := range strings.Fields(ids) {
				if phases[id] != phase {
					t.Errorf("%s phases %q want %q", id, phases[id], phase)
				}
			}
		}
	})
	t.Run("witness_links", func(t *testing.T) {
		links := map[string]string{}
		for _, o := range d.Obligations {
			for _, w := range o.Witnesses {
				if links[w.ID] != "" {
					t.Fatalf("shared witness %s", w.ID)
				}
				links[w.ID] = o.Recipe + "/" + w.Member
			}
		}
		for _, recipe := range d.Recipes {
			for _, m := range recipe.Members {
				if links[m.ID] != recipe.ID+"/"+m.ID {
					t.Errorf("unlinked %s", m.ID)
				}
			}
		}
		broken := bytes.Replace(data, []byte(`member="whole-race"`), []byte(`member="selected-race"`), 1)
		if _, err := resolve(broken); err == nil {
			t.Fatal("accepted foreign member")
		}
	})
	t.Run("independent_commands", func(t *testing.T) {
		var cwd bytes.Buffer
		if err := local(r.Root)(t.Context(), Command{Argv: []string{"pwd"}, Stdout: &cwd}); err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(cwd.String()) != r.Root {
			t.Fatalf("command ran in %q", cwd.String())
		}
		for _, recipe := range d.Recipes {
			req := forRecipe(r, recipe)
			checkDispatch(t, req, recipe.Discovery[0].Argv, "discover")
			req.AttemptID = "attempt"
			req.Manifest = &v1.ProofRecord_Manifest{
				Recipe:            recipe.ID,
				Directory:         ".",
				Argv:              recipe.Argv,
				DeclarationSha256: pin.SHA256,
				Tree:              "tree",
				Digest:            "digest",
				Coverage: &v1.ProofRecord_Coverage{
					Basis:   req.Base,
					Kind:    req.Phase,
					Members: []string{req.Expected[0].Member},
				},
			}
			kind := "aux"
			if strings.HasPrefix(recipe.ID, "go-") {
				kind = "go"
			}
			checkDispatch(t, req, recipe.Argv, kind)
			req.Manifest.DeclarationSha256 = "other"
			reject(t, req, recipe.Argv)
			req.Manifest.DeclarationSha256 = pin.SHA256
			req.Manifest.Coverage.Members = []string{"other"}
			reject(t, req, recipe.Argv)
		}
	})
	t.Run("invalid_request", func(t *testing.T) {
		for _, edit := range []func(*Request){
			func(q *Request) { q.Version++ },
			func(q *Request) { q.Expected[0].Member = "unknown" },
			func(q *Request) { q.Expected[0].Witness = "unknown" },
			func(q *Request) { q.Artifacts = q.Root },
			func(q *Request) { q.Base = "" },
			func(q *Request) { q.Phase = "unknown" },
		} {
			req := forRecipe(r, d.Recipes[0])
			edit(&req)
			reject(t, req, d.Recipes[0].Discovery[0].Argv)
		}
	})
}

func forRecipe(r Request, recipe proof.Recipe) Request {
	for _, o := range r.Pin.Effective.Obligations {
		if o.Recipe != recipe.ID {
			continue
		}
		r.Phase = o.Scope.Phases[0]
		w := o.Witnesses[0]
		r.Expected = []Expected{{Obligation: o.ID, Member: w.Member, Witness: w.ID}}
		if recipe.ID == "claims" {
			r.Claims = []Claim{
				{
					Agreement:   &v1.ProofRecord_Agreement{Contract: "contract", Version: 1, Plan: 1},
					Requirement: "R4",
					Phase:       "task",
					Argv:        []string{"true"},
					Witnesses:   []string{"proof"},
				},
			}
		}
		break
	}
	return r
}

func encoded(t *testing.T, r Request) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	if err := json.NewEncoder(&b).Encode(r); err != nil {
		t.Fatal(err)
	}
	return &b
}

func reject(t *testing.T, r Request, argv []string) {
	t.Helper()
	args := argv[3:]
	unexpected := func(context.Context, Request, proof.Recipe, Execute) (Result, error) {
		t.Fatal("invalid request reached batch")
		return Result{}, nil
	}
	if err := (stages{unexpected, unexpected, unexpected}).dispatch(
		t.Context(),
		args,
		encoded(t, r),
		io.Discard,
	); err == nil {
		t.Fatal("accepted invalid request")
	}
}

func checkDispatch(t *testing.T, r Request, argv []string, want string) {
	t.Helper()
	var got string
	record := func(kind string) handler {
		return func(_ context.Context, q Request, recipe proof.Recipe, exec Execute) (Result, error) {
			if recipe.ID != argv[4] || q.Root != r.Root || exec == nil {
				t.Fatal("lost invocation")
			}
			got = kind
			return Result{Expected: q.Expected}, nil
		}
	}
	s := stages{record("discover"), record("go"), record("aux")}
	var out bytes.Buffer
	if err := s.dispatch(t.Context(), argv[3:], encoded(t, r), &out); err != nil {
		t.Fatal(err)
	}
	var result Result
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if got != want || result.DeclarationSHA256 != r.Pin.SHA256 || result.Version != 1 ||
		result.Expected[0].Member != r.Expected[0].Member {
		t.Fatalf("bad dispatch %v: %s %+v", argv, got, result)
	}
}

func TestChildIsolationRefusal(t *testing.T) {
	r := Request{Root: t.TempDir(), Artifacts: t.TempDir(), Isolation: &proof.ChildIsolation{Launcher: "bwrap"}}
	c := Command{Argv: []string{"true"}}
	if err := r.execute()(t.Context(), c); err == nil || !strings.Contains(err.Error(), "invalid isolation") {
		t.Fatal(err)
	}
	r.Isolation.Launcher = "/nix/store/absent/bin/bwrap"
	if err := os.WriteFile(r.Root+"/.git", []byte("gitdir: /repo/.git/worktrees/attempt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	scratch := r.Artifacts + "/go-test"
	err := os.Mkdir(scratch, 0700)
	if err != nil {
		t.Fatal(err)
	}
	args, err := r.childArgs(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--unshare-all --unshare-user --disable-userns", "--cap-drop ALL --die-with-parent --new-session --clearenv", "--ro-bind /repo/.git /repo/.git", "--ro-bind " + r.Root + "/.git " + r.Root + "/.git", "--bind " + scratch + " " + scratch} {
		if !strings.Contains(strings.Join(args, " "), want) {
			t.Fatalf("missing %s in %q", want, args)
		}
	}
	if slices.Contains(args, r.Artifacts) {
		t.Fatal("private reports exposed to child")
	}
	if err = r.execute()(t.Context(), c); err == nil || !strings.Contains(err.Error(), "launcher root") {
		t.Fatal(err)
	}
}
