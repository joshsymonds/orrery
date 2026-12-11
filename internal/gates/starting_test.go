package gates

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

// startingTable is the valid argv gate alpha of gateKeys with the starting lines given.
func startingTable(lines ...string) string {
	return file(table("gates.alpha", append(gateKeys(), lines...)...))
}

// alphaDefinition is the valid argv gate alpha as a Definition, with no starting requirement.
func alphaDefinition() Definition {
	return Definition{
		Name:  "alpha",
		Argv:  []string{"/opt/tools/run", "-c", "check"},
		Limit: 1800,
		Needs: []Need{{Pool: "gate", Count: 1}, {Pool: "builds", Count: 2}},
	}
}

// startingCase is one starting key as a gates file spells it, the key's name, the same key set on a Definition and the
// requirement the key declares on its own.
type startingCase struct {
	key  string
	line string
	def  Definition
	want Requirement
}

// startingCases lists each starting key with a valid amount.
func startingCases() []startingCase {
	return []startingCase{
		{key: "cores", line: `cores = 2`, def: Definition{Cores: 2}, want: Requirement{Cores: 2}},
		{key: "cores", line: `cores = 1.5`, def: Definition{Cores: 1.5}, want: Requirement{Cores: 1.5}},
		{key: "memory", line: `memory = "3G"`, def: Definition{Memory: "3G"}, want: Requirement{MemBytes: 3 << 30}},
		{
			key: "memory", line: `memory = "512K"`, def: Definition{Memory: "512K"},
			want: Requirement{MemBytes: 512 << 10},
		},
		{key: "gpu", line: `gpu = 1`, def: Definition{GPU: 1}, want: Requirement{GPU: 1}},
		{key: "vram", line: `vram = "8G"`, def: Definition{VRAM: "8G"}, want: Requirement{VRAMBytes: 8 << 30}},
		{key: "vram", line: `vram = "2T"`, def: Definition{VRAM: "2T"}, want: Requirement{VRAMBytes: 2 << 40}},
	}
}

// TestStartingParsesEachKeyFromProjectFile: each starting key of a [gates.NAME] table reads into the Starting of the
// gate through both parsers, and all four keys together read into one requirement.
func TestStartingParsesEachKeyFromProjectFile(t *testing.T) {
	t.Parallel()
	for _, c := range startingCases() {
		for _, p := range parsers() {
			got, err := p.parse(testPath, []byte(startingTable(c.line)))
			if err != nil {
				t.Fatalf("%s with %s: %v", p.name, c.line, err)
			}
			if got[0].Starting != c.want {
				t.Errorf("%s with %s: Starting = %+v, want %+v", p.name, c.line, got[0].Starting, c.want)
			}
		}
	}
	got, err := ParseProject(testPath, []byte(startingTable(`cores = 2`, `memory = "3G"`, `gpu = 1`, `vram = "8G"`)))
	if err != nil {
		t.Fatalf("ParseProject with all four keys: %v", err)
	}
	if want := (Requirement{Cores: 2, MemBytes: 3 << 30, GPU: 1, VRAMBytes: 8 << 30}); got[0].Starting != want {
		t.Fatalf("ParseProject with all four keys: Starting = %+v, want %+v", got[0].Starting, want)
	}
}

// TestStartingParsesEachKeyFromDefinition: each starting key of a Definition reads into the Starting of the gate Define
// builds, and all four keys together read into one requirement.
func TestStartingParsesEachKeyFromDefinition(t *testing.T) {
	t.Parallel()
	for _, c := range startingCases() {
		def := alphaDefinition()
		def.Cores, def.Memory, def.GPU, def.VRAM = c.def.Cores, c.def.Memory, c.def.GPU, c.def.VRAM
		got, err := Define(def)
		if err != nil {
			t.Fatalf("Define with %+v: %v", c.def, err)
		}
		if got.Starting != c.want {
			t.Errorf("Define with %+v: Starting = %+v, want %+v", c.def, got.Starting, c.want)
		}
	}
	def := alphaDefinition()
	def.Cores, def.Memory, def.GPU, def.VRAM = 2, "3G", 1, "8G"
	got, err := Define(def)
	if err != nil {
		t.Fatalf("Define with all four keys: %v", err)
	}
	if want := (Requirement{Cores: 2, MemBytes: 3 << 30, GPU: 1, VRAMBytes: 8 << 30}); got.Starting != want {
		t.Fatalf("Define with all four keys: Starting = %+v, want %+v", got.Starting, want)
	}
}

// TestStartingDefinitionMatchesProjectFile: a gate that declares all four keys defines as the same table of a project
// file parses to, so a contract gate and a project gate read alike.
func TestStartingDefinitionMatchesProjectFile(t *testing.T) {
	t.Parallel()
	parsed, err := ParseProject(testPath, []byte(startingTable(
		`cores = 4`, `memory = "16G"`, `gpu = 2`, `vram = "24G"`,
	)))
	if err != nil {
		t.Fatalf("ParseProject: %v", err)
	}
	def := alphaDefinition()
	def.Cores, def.Memory, def.GPU, def.VRAM = 4, "16G", 2, "24G"
	got, err := Define(def)
	if err != nil {
		t.Fatalf("Define: %v", err)
	}
	if !reflect.DeepEqual(got, parsed[0]) {
		t.Fatalf("Define = %+v, ParseProject = %+v", got, parsed[0])
	}
}

// TestStartingAgentGateRefused: an agent gate that declares any starting key is refused, naming the key, through a
// gates file through both parsers and through a Definition.
func TestStartingAgentGateRefused(t *testing.T) {
	t.Parallel()
	for _, c := range startingCases() {
		want := `gate "beta": ` + c.key + " cannot sit beside agent"
		for _, p := range parsers() {
			_, err := p.parse(testPath, []byte(file(table("gates.beta", append(agentKeys(), c.line)...))))
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s with an agent and %s: err = %v, want %q", p.name, c.line, err, want)
			}
		}
		def := Definition{Name: "beta", Agent: "reviewer", Limit: 600, Must: []string{"the tests pass"}}
		def.Cores, def.Memory, def.GPU, def.VRAM = c.def.Cores, c.def.Memory, c.def.GPU, c.def.VRAM
		if _, err := Define(def); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Define an agent with %+v: err = %v, want %q", c.def, err, want)
		}
	}
}

// startingRefusal is one malformed starting value, the key it must be refused by, and the gates file line that spells
// it. A Definition has no line, since its zero values are absent rather than malformed.
type startingRefusal struct {
	key  string
	line string
	def  Definition
}

// startingRefusals lists malformed starting values that a gates file and a Definition both refuse, each by its key.
func startingRefusals() []startingRefusal {
	return []startingRefusal{
		{key: "cores", line: `cores = -1`, def: Definition{Cores: -1}},
		{key: "cores", line: `cores = nan`, def: Definition{Cores: math.NaN()}},
		{key: "cores", line: `cores = inf`, def: Definition{Cores: math.Inf(1)}},
		{key: "gpu", line: `gpu = -2.5`, def: Definition{GPU: -2.5}},
		{key: "gpu", line: `gpu = inf`, def: Definition{GPU: math.Inf(1)}},
		{key: "memory", line: `memory = "3000"`, def: Definition{Memory: "3000"}},
		{key: "memory", line: `memory = "3GB"`, def: Definition{Memory: "3GB"}},
		{key: "memory", line: `memory = "3g"`, def: Definition{Memory: "3g"}},
		{key: "memory", line: `memory = "1.5G"`, def: Definition{Memory: "1.5G"}},
		{key: "memory", line: `memory = "0G"`, def: Definition{Memory: "0G"}},
		{
			key: "memory", line: `memory = "99999999999999999999999G"`,
			def: Definition{Memory: "99999999999999999999999G"},
		},
		{key: "memory", line: `memory = "3P"`, def: Definition{Memory: "3P"}},
		{key: "vram", line: `vram = "9999999999T"`, def: Definition{VRAM: "9999999999T"}},
		{key: "vram", line: `vram = "lots"`, def: Definition{VRAM: "lots"}},
	}
}

// TestStartingMalformedValuesRefusedByKey: a starting value that is not an amount is refused, naming its gate and its
// key, through a gates file through both parsers and through a Definition.
func TestStartingMalformedValuesRefusedByKey(t *testing.T) {
	t.Parallel()
	for _, c := range startingRefusals() {
		want := `gate "alpha": ` + c.key + " "
		for _, p := range parsers() {
			_, err := p.parse(testPath, []byte(startingTable(c.line)))
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s with %s: err = %v, want it to name %q", p.name, c.line, err, want)
			}
		}
		def := alphaDefinition()
		def.Cores, def.Memory, def.GPU, def.VRAM = c.def.Cores, c.def.Memory, c.def.GPU, c.def.VRAM
		if _, err := Define(def); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Define with %+v: err = %v, want it to name %q", c.def, err, want)
		}
	}
}

// TestStartingEmptyKeyInFileRefusedByKey: a gates file that names a starting key with an empty or zero value refuses
// it by its key, since the key then says nothing. A Definition has no such form: its zero values are absent.
func TestStartingEmptyKeyInFileRefusedByKey(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ key, line string }{
		{"cores", `cores = 0`},
		{"cores", `cores = 0.0`},
		{"gpu", `gpu = 0`},
		{"memory", `memory = ""`},
		{"vram", `vram = ""`},
	} {
		want := `gate "alpha": ` + c.key + " "
		for _, p := range parsers() {
			_, err := p.parse(testPath, []byte(startingTable(c.line)))
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s with %s: err = %v, want it to name %q", p.name, c.line, err, want)
			}
		}
	}
}
