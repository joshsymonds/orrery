package workspace

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

//go:embed references.cjs
var scriptIndex string

func scriptSource(name string) bool {
	switch filepath.Ext(name) {
	case ".tsx", ".ts", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
		return true
	}
	return false
}

type useSite struct {
	Use  int    `json:"use"`
	Def  int    `json:"def"`
	File string `json:"file"`
	Name string `json:"name"`
}
type scriptMap struct {
	Declarations [][2]int  `json:"declarations"`
	Uses         []useSite `json:"uses"`
	Missing      bool      `json:"missing"`
}

// Use the controller's compiler. Neither module resolution nor the compiler
// host may read build plugins or evaluate scripts from the reviewed tree.
func compilerPaths() (string, string) {
	if bin, err := os.Executable(); err == nil {
		dir := filepath.Join(filepath.Dir(bin), "..", "libexec", "orrery")
		if _, e := os.Stat(filepath.Join(dir, "typescript.js")); e == nil {
			return filepath.Join(dir, "node"), filepath.Join(dir, "typescript.js")
		}
	}
	return "node", os.Getenv("ORRERY_REVIEW_TYPESCRIPT")
}

func (x *reviewIndex) scriptReferences(ctx context.Context, files snapshot) []reference {
	inputs := map[string]string{}
	needed := false
	for name, f := range files {
		if scriptSource(name) {
			inputs[name] = f.body
			needed = needed || len(f.changed) > 0
		}
	}
	if !needed {
		return nil
	}
	const gap = "TypeScript/JavaScript map incomplete, inspect imports and dynamic calls"
	node, compiler := compilerPaths()
	raw, err := json.Marshal(inputs)
	if err != nil || !filepath.IsAbs(compiler) {
		x.gap(gap)
		return nil
	}
	//nolint:gosec // Node and TypeScript come from the installed toolchain.
	cmd := exec.CommandContext(ctx, node, "-e", scriptIndex, compiler)
	cmd.Stdin = bytes.NewReader(raw)
	cmd.Env = []string{"LANG=C"}
	cmd.Dir = "/"
	data, err := cmd.Output()
	var result map[string]scriptMap
	if err != nil || json.Unmarshal(data, &result) != nil || len(result) != len(inputs) {
		x.gap(gap)
		return nil
	}
	return x.scriptLinks(files, result, gap)
}

func (x *reviewIndex) scriptLinks(files snapshot, result map[string]scriptMap, gap string) []reference {
	var links []reference
	for name, s := range result {
		d := files[name]
		if s.Missing {
			x.gap(gap)
		}
		for _, decl := range s.Declarations {
			d.declarations = append(d.declarations, interval{decl[0], decl[1]})
		}
		for _, r := range s.Uses {
			if target := files[r.File]; target != nil && r.Use >= 0 && r.Def >= 0 && r.Use < len(d.body) &&
				r.Def < len(target.body) {
				links = append(links, reference{d, target, r.Use, r.Def, strings.ToValidUTF8(r.Name, "")})
			}
		}
	}
	return links
}
