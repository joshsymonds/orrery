package proof

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const sampleDeclaration = `version = 1
[[recipes]]
id = "archive"
argv = ["./test"]
directory = "."
inputs = [{kind="config",name="formats",path="formats.json",required=true}]
discovery = [{kind="deps",argv=["./deps"],format="json"}]
members = [{id="read",selector="fixture",artifacts=["result"]}]
[[obligations]]
id = "reads"
recipe = "archive"
scope = {required=true,always=true,phases=["green"]}
witnesses = [{id="opens",member="read",artifact="result",assertion="Opens fixture"}]
`

type declarationFiles map[string]string

func (files declarationFiles) ReadProofBlob(_ context.Context, _, _, _, path string) (string, []byte, bool, error) {
	data, ok := files[path]
	return strings.Repeat("a", 40), []byte(data), ok, nil
}

func TestProofDeclarationV1(t *testing.T) {
	files := declarationFiles{DeclarationPath: sampleDeclaration, "formats.json": "{}"}
	req := ResolveRequest{
		Repository: "/repo",
		Host:       "host",
		Base:       strings.Repeat("b", 40),
		Authority:  "accepted contract",
	}
	pin, err := Resolve(t.Context(), files, req)
	if err != nil || pin.Effective.Recipes[0].Discovery[0].Format != "json" ||
		pin.Effective.Obligations[0].Witnesses[0].Assertion != "Opens fixture" {
		t.Fatal(pin, err)
	}
	for _, test := range []struct{ name, from, to string }{
		{"version", "version = 1", "version = 2"},
		{"unknown", "directory", "workdir"},
		{"case", "version = 1", "version = 1\nVersion = 1"},
		{"directory", `directory = "."`, `directory = "../out"`},
		{"input", `formats.json`, `/etc/passwd`},
		{"missing", `formats.json`, `absent`},
		{"missing_path", `path="formats.json",`, ``},
		{"duplicate_recipe", `[[obligations]]`, "[[recipes]]\nid='archive'\nargv=['other']\n[[obligations]]"},
		{"duplicate_witness", `[{id="opens"`, `[{id="opens",member="read",assertion="Second"},{id="opens"`},
		{"discovery", `["./deps"]`, `[]`},
		{"artifact", `artifact="result"`, `artifact="other"`},
		{"member", `member="read"`, `member="other"`},
		{"recipe", `recipe = "archive"`, `recipe = "absent"`},
		{"duplicate", `["green"]`, `["green","green"]`},
		{"duplicate_member", `[{id="read"`, `[{id="read",selector="other"},{id="read"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			bad := declarationFiles{
				DeclarationPath: strings.Replace(sampleDeclaration, test.from, test.to, 1),
				"formats.json":  "{}",
			}
			if _, resolveErr := Resolve(t.Context(), bad, req); resolveErr == nil {
				t.Fatal("accepted", bad)
			}
		})
	}
	testOverrideRefusals(t, files, req)
	t.Run("recipe_replacement", func(t *testing.T) {
		replacement := sampleDeclaration + `[[recipes]]
id = "alternate"
argv = ["./other"]
members = [{id="read",selector="alternate",artifacts=["result"]}]
`
		req.Overrides = &Overrides{
			Version:           1,
			DeclarationSha256: fmt.Sprintf("%x", sha256.Sum256([]byte(replacement))),
			Entries: []*enginev1.EpicContract_ProofOverrides_Override{
				{Obligation: "reads", Reason: "Alternate runner", Recipe: proto.String("alternate")},
			},
		}
		files[DeclarationPath] = replacement
		resolved, resolveErr := Resolve(t.Context(), files, req)
		if resolveErr != nil || resolved.Effective.Obligations[0].Recipe != "alternate" {
			t.Fatal(resolved, resolveErr)
		}
		incompatible := strings.Replace(
			replacement,
			`selector="alternate",artifacts=["result"]`,
			`selector="alternate",artifacts=["other"]`,
			1,
		)
		files[DeclarationPath] = incompatible
		req.Overrides.DeclarationSha256 = fmt.Sprintf("%x", sha256.Sum256([]byte(incompatible)))
		if _, resolveErr = Resolve(t.Context(), files, req); resolveErr == nil {
			t.Fatal("replacement lost witness artifact")
		}
	})
}

func testOverrideRefusals(t *testing.T, files declarationFiles, req ResolveRequest) {
	t.Helper()
	type entry = enginev1.EpicContract_ProofOverrides_Override
	valid := &Overrides{
		Version:           1,
		DeclarationSha256: fmt.Sprintf("%x", sha256.Sum256([]byte(sampleDeclaration))),
		Entries:           []*entry{{Obligation: "reads", Reason: "packaged", Fresh: proto.Bool(true)}},
	}
	for name, mutate := range map[string]func(*Overrides){
		"unsupported":        func(o *Overrides) { o.Version = 0 },
		"digest":             func(o *Overrides) { o.DeclarationSha256 = "different" },
		"waive":              func(o *Overrides) { o.Entries[0].Required = proto.Bool(false) },
		"unexplained":        func(o *Overrides) { o.Entries[0].Reason = " " },
		"no_fields":          func(o *Overrides) { o.Entries[0].Fresh = nil },
		"unknown_obligation": func(o *Overrides) { o.Entries[0].Obligation = "wrong" },
		"unknown_recipe":     func(o *Overrides) { o.Entries[0].Recipe = proto.String("unknown") },
		"duplicate_override": func(o *Overrides) { o.Entries = append(o.Entries, o.Entries[0]) },
	} {
		t.Run(name, func(t *testing.T) {
			req.Overrides = proto.CloneOf(valid)
			mutate(req.Overrides)
			if _, err := Resolve(t.Context(), files, req); err == nil {
				t.Fatal("accepted", req.Overrides)
			}
		})
	}
	req.Overrides = valid
	if _, err := Resolve(t.Context(), declarationFiles{}, req); err == nil {
		t.Fatal("overrides without declaration")
	}
	req.Authority = ""
	if _, err := Resolve(t.Context(), files, req); err == nil {
		t.Fatal("overrides without authority")
	}
}

func TestRepeatedDeclarationValidation(t *testing.T) {
	var cache DeclarationCache
	pin, err := Resolve(t.Context(), declarationFiles{DeclarationPath: sampleDeclaration, "formats.json": "{}"},
		ResolveRequest{Repository: "/repo", Host: "host", Base: strings.Repeat("b", 40), Authority: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	if err = cache.Validate(pin); err != nil {
		t.Fatal(err)
	}
	pin.Effective.Recipes[0].Argv[0] = "./other"
	if cache.Validate(pin) == nil {
		t.Fatal("accepted a modified effective recipe")
	}
	pin.Effective.Recipes[0].Argv[0] = "./test"
	pin.Original[0] = '!'
	pin.SHA256 = fmt.Sprintf("%x", sha256.Sum256(pin.Original))
	if cache.Validate(pin) == nil {
		t.Fatal("accepted changed malformed source")
	}
}
