package verify

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestUnknownRuntime(t *testing.T) {
	repo, c := repository(t)
	fakeSandbox(t, simulate)
	t.Setenv("VADA_EVAL_RUNTIME", "/private")
	got, err := Check(t.Context(), c, repo, change("pear", 1))
	if err == nil || got != (Result{}) || strings.Contains(err.Error(), "private") {
		t.Fatalf("expected unavailable runtime, got %+v, %v", got, err)
	}
}

func TestPostgresSandbox(t *testing.T) {
	profile := os.Getenv("VADA_EVAL_RUNTIME")
	if os.Getenv("VADA_TEST_BWRAP") != "1" || (profile != "postgres" && profile != "postgres-git") {
		t.Skip("requires real Bubblewrap and the postgres runtime")
	}
	files := map[string]string{}
	for _, path := range []string{
		"go.mod", "go.sum", "internal/store/pgtest/seed.go", "internal/store/pgtest/scratch.sh",
		"internal/store/postgres/controller.go", "internal/store/postgres/transaction.go",
		"internal/store/postgres/baseline.sql", "internal/store/postgres/changes.sql",
	} {
		data, err := os.ReadFile(filepath.Join("../../..", path))
		if err != nil {
			t.Fatal(err)
		}
		files[path] = string(data)
	}
	repo, c := repositoryWith(t, files)
	ns, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRIVATE", "example")
	t.Setenv("PGPASSWORD", "example")
	spec := c.Gold.Oracle
	oracle := strings.Replace(postgresOracle, "host-network", ns, 1)
	oracle = strings.Replace(oracle, "wantGit = false", "wantGit = "+strconv.FormatBool(profile == "postgres-git"), 1)
	spec.Patch = addFile("fruit/hidden_test.go", oracle)
	spec.Check = append([]string{"env", "GOEXPERIMENT=jsonv2"}, spec.Check...)
	spec.Preserve = append([]string{"env", "GOEXPERIMENT=jsonv2"}, spec.Preserve...)
	got, err := Check(t.Context(), c, repo, change("pear", 1))
	if err != nil || got != (Result{Behavior: true, Preservation: true}) {
		t.Fatalf("Check = %+v, %v", got, err)
	}
}

const postgresOracle = `package fruit

import (
 "os/exec"
	"os"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/store/pgtest"
)

func cluster(t *testing.T) {
	if os.Getenv("PGPASSWORD") != "" || os.Getenv("PRIVATE") != "" { t.Fatal("inherited credentials") }
	if ns, err := os.Readlink("/proc/self/ns/net"); err != nil || ns == "host-network" {
		t.Fatal("expected a private network namespace")
	}
	passwd, err := os.ReadFile("/etc/passwd")
	if err != nil || !strings.HasPrefix(string(passwd), "fixture:x:") || strings.Count(string(passwd), "\n") != 1 {
		t.Fatal("expected only the fixture account")
	}
	if os.WriteFile("probe", nil, 0600) == nil { t.Fatal("writable sources") }
	if _, err := os.Stat("/src/.git"); !os.IsNotExist(err) { t.Fatal("exposed repository") }
	const wantGit = false
 if _, err := exec.LookPath("git"); (err==nil)!=wantGit { t.Fatal("unexpected git availability") }
 if wantGit {
  cmd:=exec.Command("git","init","-q","-b","main",t.TempDir())
  if out,err:=cmd.CombinedOutput();err!=nil { t.Fatalf("git init: %v: %s",err,out) }
 }
 path := t.TempDir() + "/db"
	pgtest.Seed(t, path)
	db := pgtest.Admin(t, path)
	defer db.Close()
	var socketOnly bool
	const query = "SELECT current_setting('listen_addresses') = '' AND inet_server_addr() IS NULL"
	if err := db.QueryRow(query).Scan(&socketOnly); err != nil || !socketOnly {
		t.Fatal("expected socket-only database", err)
	}
}

func TestVadaCheck(t *testing.T) {
	cluster(t)
	if Name != "pear" { t.Fatal("wrong fruit") }
}

func TestVadaPreserve(t *testing.T) {
	cluster(t)
	if Count != 1 { t.Fatal("wrong count") }
}
`

func TestRuntimeClosure(t *testing.T) {
	const root = "/nix/store/00000000000000000000000000000000-example"
	for _, bad := range []string{"", "/", "/nix/store", "/home/user/project", root + "/bin", root + "/..", root + ":/tmp", "--bind"} {
		if storeOutput(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
	if !storeOutput(root) {
		t.Fatal("rejected a store output")
	}
}

func TestRuntimeTool(t *testing.T) {
	const prefix = "/nix/store/00000000000000000000000000000000-"
	for _, bad := range []string{"profile/bin/bash", "bash-1/lib/bash", "bash-1/bin/other", "other-1/bin/bash"} {
		if validTool(prefix+bad, "bash", "bash") {
			t.Errorf("accepted %q", bad)
		}
	}
	if !validTool(prefix+"coreutils-full-1/bin/coreutils", "cat", "coreutils") {
		t.Fatal("rejected coreutils multicall binary")
	}
}

func TestRuntimeDefault(t *testing.T) {
	t.Setenv("VADA_EVAL_RUNTIME", "")
	profile, err := runtimeFor(t.Context(), t.TempDir())
	if err != nil || profile.path != "/go/bin" || len(profile.args) != 0 {
		t.Fatalf("expected Go alone, got %+v, %v", profile, err)
	}
}

func TestRuntimeRejectsNonStoreTool(t *testing.T) {
	t.Setenv("VADA_EVAL_RUNTIME", "postgres")
	repo, c := repository(t)
	fakeSandbox(t, simulate)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bash"), []byte("exit 1"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if _, err := Check(t.Context(), c, repo, ""); err == nil || strings.Contains(err.Error(), dir) {
		t.Fatalf("expected unavailable runtime, got %v", err)
	}
}
