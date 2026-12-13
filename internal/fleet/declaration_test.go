package fleet

import (
	"slices"
	"strings"
	"testing"
)

const loomDraft = `version = 1
[profiles.weave]
argv = ["tools/loom", "test", "--label", "blue paper"]
tree = "pkg"
base = "edited"
edits = ["test/pattern"]
locality = "origin"
routes = [{class="lab", name="build"}, {class="studio", name="test"}]
toolchain = {lock="loom.lock", entry="loom-4", cache="attempt"}
inputs = {portable=["samples"], site_bound=["local/raw"]}
outputs = {paths=["out/log"], max_bytes=4096, return="local", dump="deny"}
capabilities = {platform="linux-amd64", tools=["loom"], gpu="violet", icd="ink-icd", fork="ink-r7", heap="shared"}
exclusive = {host=false, device=true, resources=["press"]}
minimum = {cpu_cores=0.5, ram_bytes=0, gpu_count=1, vram_bytes=512}
estimate = {cpu_cores=3, gpu_count=0}
`

func TestFleetR1_Declaration(t *testing.T) {
	var parser Parser = TOMLParser{}
	doc, err := parser.Parse([]byte(loomDraft))
	if err != nil {
		t.Fatal(err)
	}
	profile := doc.Profiles["weave"]
	if !slices.Equal(profile.Argv, []string{"tools/loom", "test", "--label", "blue paper"}) ||
		profile.Capabilities.Fork != "ink-r7" || profile.Capabilities.Heap != HeapShared ||
		!profile.Exclusive.Device || profile.Routes[1].Name != "test" || profile.Inputs.SiteBound[0] != "local/raw" {
		t.Fatal("fourth-project literal invocation or requirements lost")
	}
	minimum, estimate := profile.Minimum.Wire(), profile.Estimate.Wire()
	if minimum.GetCpuCores() != .5 || minimum.RamBytes == nil || minimum.GetRamBytes() != 0 ||
		minimum.GetGpuCount() != 1 || minimum.GetVramBytes() != 512 || estimate.GetCpuCores() != 3 ||
		estimate.GpuCount == nil || estimate.GetGpuCount() != 0 || estimate.RamBytes != nil || estimate.VramBytes != nil {
		t.Fatal("optional dimensions or hard/estimate separation lost")
	}
	t.Logf(
		"fourth-project Loom draft inspected before install: literal argv=%q minimum=%v estimate=%v",
		profile.Argv,
		minimum,
		estimate,
	)
	strict := strings.Replace(strings.TrimPrefix(loomDraft, "version = 1\n"), "weave", "strict", 1)
	both := loomDraft + strings.Replace(strict, "test\",", "strict\",", 1)
	if _, err = parser.Parse([]byte(both)); err != nil {
		t.Fatalf("distinct literal commands: %v", err)
	}
	first := `lock_sha256="` + strings.Repeat("a", 64) + `", `
	second := `lock_sha256="` + strings.Repeat("b", 64) + `", `
	public := strings.Replace(both, `site_bound=["local/raw"]`, `site_bound=[]`, 1)
	refuseDraft(t, strings.Replace(public, `"samples"`, `"local/raw/key"`, 1), "site-bound")
	refuseDraft(t, loomDraft+strict, "ambiguous literal")
	refuseDraft(t, strings.Replace(both, "loom.lock", "other.lock", 1), "conflicting locks")
	refuseDraft(
		t,
		strings.Replace(strings.ReplaceAll(both, `lock="loom.lock"`, first+`lock="loom.lock"`), first, second, 1),
		"conflicting toolchain lock digests",
	)
	for label, change := range invalidDrafts() {
		t.Run(label, func(t *testing.T) {
			refuseDraft(t, strings.Replace(loomDraft, change[0], change[1], 1), change[2])
		})
	}
}

func refuseDraft(t *testing.T, draft, reason string) {
	t.Helper()
	_, err := (TOMLParser{}).Parse([]byte(draft))
	if err == nil || !strings.Contains(err.Error(), reason) || strings.Contains(err.Error(), "private-value") {
		t.Fatalf("want redacted refusal %q, got %v", reason, err)
	}
	t.Logf("draft refused: %v", err)
}

func invalidDrafts() map[string][3]string {
	return map[string][3]string{
		"incompatible version":         {"version = 1", "version = 2", "incompatible"},
		"wrong version type":           {"version = 1", "version = 1.0", "field type"},
		"release authority":            {"version = 1", "version = 1\n[release]\nrunners = []", "authority"},
		"placement authority":          {"argv =", "machine = 'private-value'\nargv =", "authority"},
		"route credentials":            {"class=", "token='private-value', class=", "authority"},
		"unknown capability":           {"gpu=", "install='private-value', gpu=", "authority"},
		"case folded key":              {"gpu=", "GPU=", "unknown"},
		"duplicate key":                {"gpu=", "gpu='other', gpu=", "TOML"},
		"missing required boolean":     {"host=false, ", "", "required"},
		"empty optional lock digest":   {"lock=", `lock_sha256="", lock=`, "required"},
		"negative estimate":            {"cpu_cores=3", "cpu_cores=-1", "estimate"},
		"nonfinite":                    {"0.5", "nan", "minimum"},
		"fractional GPU":               {"gpu_count=1", "gpu_count=1.25", "field type"},
		"negative bytes":               {"4096", "-1", "output"},
		"site bound return":            {`return="local"`, `return="return"`, "locality"},
		"site bound portable":          {`locality = "origin"`, `locality = "portable"`, "locality"},
		"dump widens return":           {`dump="deny"`, `dump="return"`, "output"},
		"invalid heap":                 {"shared", "unrestricted", "capability"},
		"endpoint":                     {`name="test"`, `name="private-value.example"`, "route"},
		"tree traversal":               {`"pkg"`, `"../src"`, "unsafe"},
		"git metadata":                 {"out/log", ".Git/config", "unsafe"},
		"absolute path":                {"out/log", "/log", "unsafe"},
		"pattern":                      {"out/log", "out/*", "unsafe"},
		"overlapping edit and lock":    {"test/pattern", "loom.lock", "overlapping"},
		"overlapping inputs":           {"samples", "local", "overlapping"},
		"overlapping output and input": {"out/log", "samples/result", "overlapping"},
		"pristine edits":               {"edited", "commit", "edits"},
		"forged cache":                 {"attempt", "global", "cache"},
	}
}
