package hosts_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hosts"
)

// classesTestHosts is the hosts file that every classes test reads: the controller ultraviolet, and two hosts.
const classesTestHosts = `name = "ultraviolet"

[[hosts]]
name = "vermissian"
address = "vermissian.example.ts.net:7443"

[[hosts]]
name = "gnomon"
address = "gnomon.example.ts.net:7443"
`

// fixedClassTOML is one fixed class: a class of the two hosts of classesTestHosts.
const fixedClassTOML = `[[classes]]
name = "workers"
address = "{name}.example.ts.net:7443"
reach = ["ultraviolet"]
hosts = ["vermissian", "gnomon"]
`

// launchedClassTOML is one launched class, launched and retired by the controller.
const launchedClassTOML = `[[classes]]
name = "gates"
address = "{name}.example.ts.net:7443"
reach = ["gnomon"]
launcher = "ultraviolet"
launch = ["launch-gate"]
retire = ["retire-gate"]
list = ["list-gates"]
limit = 900
most = 2
`

// hostsConfig writes the hosts file of classesTestHosts under a fresh XDG_CONFIG_HOME, and returns that config.
func hostsConfig(t *testing.T) string {
	t.Helper()
	config := t.TempDir()
	dir := filepath.Join(config, "orrery")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hosts.toml"), []byte(classesTestHosts), 0o600); err != nil {
		t.Fatal(err)
	}
	return config
}

// classesEnv writes classesTOML as the classes file beside the hosts file of hostsConfig. It returns the environment
// that names that config.
func classesEnv(t *testing.T, classesTOML string) func(string) string {
	t.Helper()
	config := hostsConfig(t)
	if err := os.WriteFile(filepath.Join(config, "orrery", "classes.toml"), []byte(classesTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	return envWith(config)
}

// loadClasses reads the classes file that getenv names against the hosts file that getenv names.
func loadClasses(t *testing.T, getenv func(string) string) ([]hosts.Class, error) {
	t.Helper()
	known, err := hosts.Load(getenv)
	if err != nil {
		t.Fatalf("Load hosts file: %v", err)
	}
	return hosts.LoadClasses(getenv, known)
}

// requireClassRefused asserts that LoadClasses refuses classesTOML, and that the error names the classes file and
// each of want.
func requireClassRefused(t *testing.T, classesTOML string, want ...string) {
	t.Helper()
	getenv := classesEnv(t, classesTOML)
	path, err := hosts.ClassesPath(getenv)
	if err != nil {
		t.Fatalf("ClassesPath: %v", err)
	}
	_, err = loadClasses(t, getenv)
	if err == nil {
		t.Fatalf("LoadClasses accepted %q, want a refusal", classesTOML)
	}
	for _, name := range append([]string{path}, want...) {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("LoadClasses error %q does not name %q", err, name)
		}
	}
}

func TestClassesFixedClassParsesWhole(t *testing.T) {
	classes, err := loadClasses(t, classesEnv(t, fixedClassTOML))
	if err != nil {
		t.Fatalf("LoadClasses: %v", err)
	}
	want := []hosts.Class{{
		Name:    "workers",
		Address: "{name}.example.ts.net:7443",
		Reach:   []string{"ultraviolet"},
		Hosts:   []string{"vermissian", "gnomon"},
	}}
	if !reflect.DeepEqual(classes, want) {
		t.Errorf("LoadClasses = %+v, want %+v", classes, want)
	}
}

func TestClassesLaunchedClassParsesWhole(t *testing.T) {
	classes, err := loadClasses(t, classesEnv(t, launchedClassTOML))
	if err != nil {
		t.Fatalf("LoadClasses: %v", err)
	}
	want := []hosts.Class{{
		Name:     "gates",
		Address:  "{name}.example.ts.net:7443",
		Reach:    []string{"gnomon"},
		Launcher: "ultraviolet",
		Launch:   []string{"launch-gate"},
		Retire:   []string{"retire-gate"},
		List:     []string{"list-gates"},
		Limit:    900 * time.Second,
		Most:     2,
	}}
	if !reflect.DeepEqual(classes, want) {
		t.Errorf("LoadClasses = %+v, want %+v", classes, want)
	}
	if !classes[0].Launched() {
		t.Errorf("Launched() = false for a class with a launcher")
	}
}

func TestClassesMissingFileIsNoClass(t *testing.T) {
	classes, err := loadClasses(t, envWith(hostsConfig(t)))
	if err != nil {
		t.Fatalf("LoadClasses with no classes file: %v", err)
	}
	if len(classes) != 0 {
		t.Errorf("LoadClasses with no classes file = %+v, want no class", classes)
	}
}

func TestClassesRefusesUnknownKey(t *testing.T) {
	t.Run("in a class", func(t *testing.T) {
		requireClassRefused(t, fixedClassTOML+`location = "gnomon"
`, `class "workers"`, "key location")
	})
	t.Run("at the top level", func(t *testing.T) {
		requireClassRefused(t, "bogus = 1\n"+fixedClassTOML, "unknown key bogus")
	})
}

func TestClassesRefusesUnknownHost(t *testing.T) {
	t.Run("a fixed class's host", func(t *testing.T) {
		requireClassRefused(t, strings.Replace(fixedClassTOML, `"gnomon"]`, `"nowhere"]`, 1),
			`class "workers"`, "key hosts", `unknown host "nowhere"`)
	})
	t.Run("the controller is not a host", func(t *testing.T) {
		requireClassRefused(t, strings.Replace(fixedClassTOML, `"gnomon"]`, `"ultraviolet"]`, 1),
			`class "workers"`, "key hosts", `unknown host "ultraviolet"`)
	})
	t.Run("a reach host", func(t *testing.T) {
		requireClassRefused(t, strings.Replace(fixedClassTOML, `reach = ["ultraviolet"]`, `reach = ["nowhere"]`, 1),
			`class "workers"`, "key reach", `unknown host "nowhere"`)
	})
}

func TestClassesRefusesUnknownLauncher(t *testing.T) {
	requireClassRefused(t, strings.Replace(launchedClassTOML, `launcher = "ultraviolet"`, `launcher = "nowhere"`, 1),
		`class "gates"`, "key launcher", `unknown launcher "nowhere"`)
}

func TestClassesRefusesMostBelowOne(t *testing.T) {
	for _, most := range []string{"0", "-1"} {
		t.Run(most, func(t *testing.T) {
			requireClassRefused(t, strings.Replace(launchedClassTOML, "most = 2", "most = "+most, 1),
				`class "gates"`, "key most", most+" is below 1")
		})
	}
}

// TestClassesRefusesBrokenClass refuses each class whose keys break a rule that the other refusals do not cover.
func TestClassesRefusesBrokenClass(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    []string
	}{
		{
			name:    "hosts and a launcher",
			content: fixedClassTOML + "launcher = \"ultraviolet\"\n",
			want:    []string{`class "workers"`, "key hosts", "names both"},
		},
		{
			name: "neither hosts nor a launcher",
			content: `[[classes]]
name = "workers"
address = "{name}.example.ts.net:7443"
reach = ["ultraviolet"]
`,
			want: []string{`class "workers"`, "key hosts", "names neither"},
		},
		{
			name:    "a launched limit that is not above zero",
			content: strings.Replace(launchedClassTOML, "limit = 900", "limit = 0", 1),
			want:    []string{`class "gates"`, "key limit", "is not from 1 to"},
		},
		{
			name:    "a launched limit too long for a duration",
			content: strings.Replace(launchedClassTOML, "limit = 900", "limit = 9223372037", 1),
			want:    []string{`class "gates"`, "key limit", "is not from 1 to"},
		},
		{
			name:    "a launched limit that is not whole seconds",
			content: strings.Replace(launchedClassTOML, "limit = 900", "limit = 1.5", 1),
			want:    []string{`class "gates"`, "key limit"},
		},
		{
			name:    "an empty launch argv",
			content: strings.Replace(launchedClassTOML, `launch = ["launch-gate"]`, "launch = []", 1),
			want:    []string{`class "gates"`, "key launch", "is an empty argv"},
		},
		{
			name:    "an address without {name}",
			content: strings.Replace(launchedClassTOML, "{name}", "gnomon", 1),
			want:    []string{`class "gates"`, "key address", "does not contain {name}"},
		},
		{
			name:    "a fixed class with a most",
			content: fixedClassTOML + "most = 1\n",
			want:    []string{`class "workers"`, "key most", "a fixed class takes no most"},
		},
		{
			name:    "a launched class without a most",
			content: strings.Replace(launchedClassTOML, "most = 2\n", "", 1),
			want:    []string{`class "gates"`, "key most", "missing"},
		},
		{
			name:    "reach that names no host",
			content: strings.Replace(fixedClassTOML, `reach = ["ultraviolet"]`, "reach = []", 1),
			want:    []string{`class "workers"`, "key reach", "names no host"},
		},
		{
			name:    "a class named twice",
			content: fixedClassTOML + "\n" + fixedClassTOML,
			want:    []string{`class "workers"`, "key name", "named twice"},
		},
		{
			name:    "a name that is not a hosts name",
			content: strings.Replace(fixedClassTOML, `name = "workers"`, `name = "Workers"`, 1),
			want:    []string{"class 1", "key name", "lowercase letters"},
		},
		{
			name:    "a class with no name",
			content: strings.Replace(fixedClassTOML, "name = \"workers\"\n", "", 1),
			want:    []string{"class 1", "key name", "missing"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireClassRefused(t, tc.content, tc.want...)
		})
	}
}
