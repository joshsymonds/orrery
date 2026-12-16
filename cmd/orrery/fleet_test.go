package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const kilnProfile = `[profiles.normal]
argv=["make","test"]
tree="."
base="edited"
edits=["src/glaze"]
locality="origin"
routes=[{class="studio",name="fire"}]
toolchain={lock="kiln.lock",entry="kiln-env",cache="attempt"}
inputs={portable=["tiles"],site_bound=["private-value"]}
outputs={paths=["out/heat"],max_bytes=42,return="local",dump="local"}
capabilities={platform="linux-amd64",tools=["kiln"],gpu="green",icd="driver",fork="release",heap="either"}
exclusive={host=false,device=true,resources=["clay"]}
minimum={gpu_count=1,vram_bytes=256}
estimate={cpu_cores=1.5}
`

type kiln struct{ root, config, code, installed, linked, doc string }

func (k kiln) git(t *testing.T, args ...string) string {
	t.Helper()
	out, err := hostexec.NewLocal().Git(t.Context(), hostexec.GitCall{Dir: k.root, Args: args, Env: []string{
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=test", "GIT_COMMITTER_NAME=test",
		"GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_EMAIL=test@example.invalid",
		"GIT_AUTHOR_DATE=2001-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2001-01-01T00:00:00Z",
	}})
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func kilnWrite(t *testing.T, dir, name, body string) {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newKiln(t *testing.T) kiln {
	t.Helper()
	k := kiln{root: t.TempDir(), config: t.TempDir(), linked: filepath.Join(t.TempDir(), "linked")}
	k.git(t, "init", "-q", "-b", "main")
	kilnWrite(t, k.root, "kiln.lock", "v1")
	kilnWrite(t, k.root, "Makefile", "test check:\n\ttouch "+filepath.Join(k.config, "executed")+"\n")
	k.git(t, "add", ".")
	k.git(t, "commit", "-qm", "code")
	k.code = k.git(t, "rev-parse", "HEAD")
	strict := strings.NewReplacer("profiles.normal", "profiles.strict", `"test"`, `"check","--strict","private-value"`).
		Replace(kilnProfile)
	k.doc = "version=1\n" + kilnProfile + strict
	kilnWrite(t, k.root, fleet.DeclarationPath, k.doc)
	k.git(t, "add", ".")
	k.git(t, "commit", "-qm", "manifest")
	k.installed = k.git(t, "rev-parse", "HEAD")
	k.git(t, "worktree", "add", "--detach", k.linked, k.code)
	kilnWrite(t, k.config, "orrery/hosts.toml", `name="controller"
default="desk"
[[hosts]]
name="desk"
address="private.invalid:7443"
[[hosts]]
name="worker"
address="other.invalid:7443"`)
	kilnWrite(t, k.config, "orrery/classes.toml", `[[classes]]
name="studio"
address="{name}.invalid"
hosts=["desk"]
reach=["desk"]
[[classes]]
name="cloud"
address="{name}.invalid"
reach=["worker"]
launcher="desk"
launch=["touch","MARKER"]
list=["touch","MARKER"]
retire=["touch","MARKER"]
limit=120
most=1`)
	t.Chdir(k.root)
	return k
}

func (k kiln) inspect(t *testing.T, want int, file string, options ...string) string {
	t.Helper()
	text := k.runInspection(t, want, file, options...)
	if _, err := os.Lstat(filepath.Join(k.config, "state")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("state canary changed")
	}
	return text
}

func (k kiln) runInspection(t *testing.T, want int, file string, options ...string) string {
	t.Helper()
	var out, stderr bytes.Buffer
	args := append(
		[]string{"--socket", filepath.Join(k.config, "absent.sock"), "fleet", "validate", "--explain"},
		options...)
	code := run(
		append(args, file),
		nil,
		&out,
		&stderr,
		envFrom(map[string]string{"XDG_CONFIG_HOME": k.config, "XDG_STATE_HOME": filepath.Join(k.config, "state")}),
	)
	text := out.String() + stderr.String()
	for _, secret := range []string{"private-value", ".invalid", "MARKER", k.root, k.config, "touch"} {
		if strings.Contains(text, secret) {
			t.Fatal("unredacted output")
		}
	}
	if code != want || (want == exitOK && stderr.Len() != 0) || (want != exitOK && out.Len() != 0) {
		t.Fatalf("exit %d: %s", code, text)
	}
	for _, name := range []string{filepath.Join(k.config, "executed"), "MARKER", filepath.Join(k.linked, fleet.DeclarationPath)} {
		if _, err := os.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("canary changed: %s", name)
		}
	}
	return text
}

func requireFleetText(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Fatalf("missing %q in %s", part, text)
		}
	}
}

func (k kiln) snapshotDB(t *testing.T, current bool) (*sql.DB, string) {
	t.Helper()
	path, err := store.Path(envFrom(map[string]string{"XDG_STATE_HOME": filepath.Join(k.config, "state")}))
	if err != nil {
		t.Fatal(err)
	}
	if current {
		storetest.Seed(t, path)
	} else if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	return db, path
}

func TestFleetR1_LegacySnapshot(t *testing.T) {
	k := newKiln(t)
	db, path := k.snapshotDB(t, false)
	_, err := db.ExecContext(t.Context(), `CREATE TABLE goose_db_version (
		id INTEGER PRIMARY KEY, version_id INTEGER NOT NULL, is_applied INTEGER NOT NULL);
		INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1), (124, 1)`)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	checkStore := func() {
		t.Helper()
		var version, tables int
		checkErr := db.QueryRowContext(t.Context(), `SELECT max(version_id),
			(SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('host_reports','host_health','fleet_hosts'))
			FROM goose_db_version WHERE is_applied=1`).Scan(&version, &tables)
		if checkErr != nil || version != 124 || tables != 0 {
			t.Fatalf("version=%d inventory tables=%d: %v", version, tables, checkErr)
		}
		after, readErr := os.ReadFile(path)
		if readErr != nil || !bytes.Equal(before, after) {
			t.Fatalf("changed legacy database: %v", readErr)
		}
	}
	checkStore()
	draft := k.runInspection(t, exitOK, fleet.DeclarationPath)
	requireFleetText(t, draft, "Valid pre-activation declaration", "Explicit draft", "classes=2",
		"recorded observations unavailable", "execution inactive", "never authorized", "no local fallback",
		"no admission or spending authority", `profile strict argv=["make" "check" "--strict" "<redacted:`)
	t.Log("exit 0, stdout only: valid offline draft, recorded observations unavailable")
	t.Log("execution inactive, never authorized, no admission or spending authority, no local fallback")
	for _, probe := range []string{
		"synthetic missing GPU: control pass, denied gpu/capabilities.gpu",
		"synthetic unreachable route[0]: control pass, denied unreachable/routes.name",
		"synthetic conflicting device lease: control pass, denied busy/exclusive.device",
		"synthetic unsafe output: control pass, denied artifact/outputs.paths",
	} {
		requireFleetText(t, draft, probe)
		t.Log(probe)
	}
	checkStore()
	kilnWrite(t, k.root, fleet.DeclarationPath, strings.Replace(k.doc, "studio", "absent", 1))
	refusal := k.runInspection(t, exitFailure, fleet.DeclarationPath)
	requireFleetText(t, refusal, "fleet validation refused (no fallback): missing class in private inventory")
	t.Logf("exit %d, stderr only: %s", exitFailure, refusal)
	checkStore()
	t.Log("Goose version 124, no inventory tables, bytes unchanged; no execution, fallback or secret disclosure")
}

func TestFleetR1_CurrentSnapshotFault(t *testing.T) {
	k := newKiln(t)
	db, _ := k.snapshotDB(t, true)
	empty := k.runInspection(t, exitOK, fleet.DeclarationPath)
	requireFleetText(t, empty, "store unavailable=false")
	if strings.Contains(empty, "recorded observations unavailable") {
		t.Fatal("empty current inventory reported as unavailable")
	}
	t.Log("empty current inventory available before damage")
	if _, err := db.ExecContext(t.Context(), `DROP TABLE fleet_hosts`); err != nil {
		t.Fatal(err)
	}
	refusal := k.runInspection(t, exitFailure, fleet.DeclarationPath)
	if refusal != "orrery: fleet inventory: cannot read controller fleet snapshot\n" {
		t.Fatal("expected only the sanitized controller snapshot error")
	}
	t.Logf("damaged current schema: exit %d, empty stdout, no SQL or path in stderr: %s", exitFailure, refusal)

	// With only the applied version changed, that same absence is expected.
	if _, err := db.ExecContext(t.Context(), `DELETE FROM goose_db_version WHERE version_id>220`); err != nil {
		t.Fatal(err)
	}
	prior := k.runInspection(t, exitOK, fleet.DeclarationPath)
	requireFleetText(t, prior, "recorded observations unavailable", "never authorized")
	t.Log("same missing table at version 220: unavailable observations, not a snapshot fault")
}

func TestFleetR1_ExplainBeforeActivation(t *testing.T) {
	k := newKiln(t)
	draft := k.inspect(t, exitOK, fleet.DeclarationPath)
	requireFleetText(
		t,
		draft,
		"Explicit draft",
		"unpinned",
		"profile normal argv=[\"make\" \"test\"]",
		`profile strict argv=["make" "check" "--strict" "<redacted:`,
		"execution inactive",
		"Old readers",
		"never authorized",
		"cache=attempt",
		"site-bound=",
		"dump=local",
		"advisory free",
		"gpu_count=1",
		"cpu_cores=1.5",
		"price unknown",
		"billable elapsed unknown",
		"missing ICD",
		"missing fork",
		"conflicting device lease",
		"forbidden relocation",
		"site mismatch",
		"unsafe output",
		"classes=2",
	)
	t.Log(draft)
	common := filepath.Join(k.root, ".git")
	project := k.inspect(t, exitOK, fleet.DeclarationPath, "--code", k.installed, "--common-dir", common)
	requireFleetText(t, project, "FLEET_SOURCE_PROJECT", "code commit="+k.installed)
	t.Log(strings.Split(project, " synthetic")[0])
	k.git(t, "update-ref", fleet.InstalledRef, k.installed)
	file := filepath.Join(k.linked, fleet.DeclarationPath)
	installed := k.inspect(
		t,
		exitOK,
		file,
		"--code",
		k.code,
		"--common-dir",
		common,
		"--installed",
		k.installed,
		"--profile",
		"strict",
	)
	requireFleetText(
		t,
		installed,
		"FLEET_SOURCE_INSTALLED",
		"synthetic toolchain digest: control pass",
		"code commit="+k.code,
		"declaration commit="+k.installed,
		"ref="+fleet.InstalledRef,
		"blob="+k.git(t, "rev-parse", k.installed+":"+fleet.DeclarationPath),
		fmt.Sprintf("lock sha256=%x", sha256.Sum256([]byte("v1"))),
		fmt.Sprintf("declaration sha256=%x", sha256.Sum256([]byte(k.doc))),
	)
	t.Log(strings.Split(installed, " synthetic")[0])
}

func TestFleetR1_ExplainRefusals(t *testing.T) {
	k := newKiln(t)
	refuse := func(cause, file string, args ...string) {
		t.Helper()
		text := k.inspect(t, exitFailure, file, args...)
		requireFleetText(t, text, cause, "no fallback")
		t.Log(text)
	}
	for _, tc := range [][3]string{{"missing class", "studio", "absent"}, {"incompatible fleet version", "version=1", "version=2"}, {"unknown capability", "tools=", `mystery="private-value",tools=`}} {
		kilnWrite(t, k.root, fleet.DeclarationPath, strings.Replace(k.doc, tc[1], tc[2], 1))
		refuse(tc[0], fleet.DeclarationPath)
	}
	kilnWrite(t, k.root, fleet.DeclarationPath, k.doc)
	refuse("unreachable route", fleet.DeclarationPath, "--origin", "worker")
	common := filepath.Join(k.root, ".git")
	file := filepath.Join(k.linked, fleet.DeclarationPath)
	pins := []string{"--common-dir", common, "--code", k.code, "--installed", k.installed}
	k.git(t, "update-ref", fleet.InstalledRef, k.installed)
	refuse(
		"ambiguous project",
		fleet.DeclarationPath,
		"--common-dir",
		common,
		"--code",
		k.installed,
		"--installed",
		k.installed,
	)
	refuse("missing required fleet profile", file, append(pins, "--profile", "absent")...)
	refuse("changed declaration", file, append(pins, "--expect-sha256", strings.Repeat("0", 64))...)
	k.git(t, "update-ref", fleet.InstalledRef, k.code)
	refuse("stale", file, pins...)
	if k.git(t, "rev-parse", fleet.InstalledRef) != k.code || k.git(t, "status", "--porcelain") != "" {
		t.Fatal("repository changed")
	}
	t.Log("canaries intact: zero execution, mutation or fallback; no store or linked declaration created")
}

// The launcher's premeasurement query is its own subcommand. A refused request
// reaches the strict handler and writes nothing, so the controller reads no key.
func TestFleetLauncherPremeasureQueryIsStrict(t *testing.T) {
	xdg := t.TempDir()
	if err := os.Chmod(xdg, 0700); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		if k == "XDG_STATE_HOME" {
			return xdg
		}
		return ""
	}
	var out bytes.Buffer
	err := fleetCommand(t.Context(), []string{"launcher-premeasure-pin", `{"Slot":"slot"}`}, &out, getenv)
	if err == nil || !strings.Contains(err.Error(), "launcher premeasure pin") {
		t.Fatalf("incomplete premeasure request err = %v, want the premeasure query refusal", err)
	}
	if out.Len() != 0 {
		t.Fatalf("refused premeasure query wrote %q", out.String())
	}
	if err := fleetCommand(t.Context(), []string{"launcher-premeasure-pin"}, &out, getenv); err == nil {
		t.Fatal("premeasure query accepted no request")
	}
}
