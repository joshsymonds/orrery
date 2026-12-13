package fleet

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFleetR1_ProbeCoverage(t *testing.T) {
	t.Parallel()
	draft := strings.NewReplacer(`host=false`, `host=true`, `dump="deny"`, `dump="local"`, `tools=["loom"]`, `tools=["loom","lint"]`, `ram_bytes=0`, `ram_bytes=1`, `["press"]`, `["press","screen"]`, `["out/log"]`, `["out/log","out/data"]`).
		Replace(loomDraft)
	doc, err := (TOMLParser{}).Parse([]byte(draft))
	if err != nil {
		t.Fatal(err)
	}
	p := doc.Profiles["weave"]
	expected := map[string]string{
		"unreachable route[0]":          "unreachable/routes.name",
		"unreachable route[1]":          "unreachable/routes.name",
		"missing tool[0]":               "tool/capabilities.tools",
		"missing tool[1]":               "tool/capabilities.tools",
		"platform mismatch":             "platform/capabilities.platform",
		"missing GPU":                   "gpu/capabilities.gpu",
		"missing ICD":                   "icd/capabilities.icd",
		"missing fork":                  "fork/capabilities.fork",
		"missing heap":                  "heap/capabilities.heap",
		"toolchain lock":                "toolchain/toolchain",
		"toolchain entry":               "toolchain/toolchain",
		"toolchain cache":               "toolchain/toolchain",
		"conflicting host lease":        "busy/exclusive.host",
		"conflicting device lease":      "busy/exclusive.device",
		"conflicting resource lease[0]": "busy/exclusive.resources",
		"conflicting resource lease[1]": "busy/exclusive.resources",
		"site mismatch":                 "site/inputs.site_bound",
		"forbidden relocation":          "locality/locality",
		"unsafe input":                  "input/inputs",
		"private output path[0]":        "path/outputs.paths",
		"private output path[1]":        "path/outputs.paths",
		"unsafe output":                 "artifact/outputs.paths",
		"nonregular output":             "artifact/outputs.paths",
		"combined output size":          "size/outputs.max_bytes",
		"output delivery local":         "return/outputs.return",
		"dump delivery local":           "dump/outputs.dump",
		"CPU total":                     "insufficient/minimum.cpu_cores",
		"RAM total":                     "insufficient/minimum.ram_bytes",
		"GPU count":                     "insufficient/minimum.gpu_count",
		"VRAM per device":               "insufficient/minimum.vram_bytes",
	}
	var prober Prober = Counterchecks{}
	cases, err := prober.Probes(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, probe := range cases {
		result := prober.RunProbe(Constraints{}, probe)
		control := (Constraints{}).Check(probe.Control)
		reason := expected[probe.Label]
		if !control.Satisfied || !result.Passed ||
			!slices.ContainsFunc(result.Observed, func(d Diagnostic) bool { return d.Code+"/"+d.Field == reason }) {
			t.Fatalf("%s: control=%v result=%+v", probe.Label, control.Findings, result)
		}
		t.Logf("synthetic %s: control matched=%t; denial matched %s", probe.Label, control.Satisfied, reason)
		delete(expected, probe.Label)
	}
	if len(expected) != 0 {
		t.Fatalf("unproved restrictions %v", expected)
	}
	wrong := cases[0]
	wrong.Counterexample = cases[1].Control
	wrong.Counterexample.Inventory.Classes = nil
	if prober.RunProbe(Constraints{}, wrong).Passed {
		t.Fatal("unrelated class denial proved reach")
	}
	p.Capabilities.ICD = ""
	fewer, err := prober.Probes(p)
	if err != nil || len(fewer) != len(cases)-1 ||
		slices.ContainsFunc(fewer, func(probe Probe) bool { return probe.Expected.Code == "icd" }) {
		t.Fatalf("ICD coverage did not follow profile: %v", err)
	}
	t.Log("removed ICD: only its probe disappeared; unrelated denial refused")
	checkPrivateValidation(t, draft, cases[0].Control.Inventory)
}

func checkPrivateValidation(t *testing.T, draft string, inv Inventory) {
	t.Helper()
	// Supply both declared routes without turning controller evidence into a
	// synthetic permission. Only one class has recorded elapsed time.
	alt := inv.Routes[0]
	alt.Route = Route{Name: "test", Class: "studio"}
	inv.Routes = append(inv.Routes, alt)
	inv.Classes = append(inv.Classes, Class{Name: "studio", Hosts: []string{"pc"}, Reach: []string{"pc"}})
	elapsed := time.Minute
	inv.Facts.Providers = []Provider{
		{Class: "studio", Instances: []Instance{{ID: "private-value", Billable: &elapsed}}},
	}
	in := Inspection{Draft: []byte(draft), Inventory: inv}
	var validator Validator = Offline{}
	out, err := validator.Validate(t.Context(), in)
	if err != nil || !out.Valid || len(out.Profiles) != 1 {
		t.Fatalf("private validation: %v", err)
	}
	detail := out.Profiles[0]
	if detail.Billable == nil || *detail.Billable != elapsed || detail.HourlyUSD != nil || len(detail.Checks) != 2 ||
		!detail.Checks[0].Satisfied ||
		detail.Checks[0].Usable.VRAMBytes == nil {
		t.Fatal("private totals or elapsed/unknown price lost")
	}
	in.Inventory.Known.ICDs = []string{"different"}
	if out, err = validator.Validate(
		t.Context(),
		in,
	); err == nil || out.Valid ||
		!strings.Contains(err.Error(), "unknown capability") {
		t.Fatalf("synthetic inventory hid missing ICD catalog entry: %v", err)
	}
	in.Inventory = inv
	in.Inventory.OutputCap.Dump = DeliveryDeny
	if out, err = validator.Validate(
		t.Context(),
		in,
	); err == nil || out.Valid ||
		!strings.Contains(err.Error(), "outputs.dump") {
		t.Fatalf("private dump restriction lost: %v", err)
	}
}
