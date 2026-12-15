package node

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// readAboveRootsFixture is an agent whose one root lies two folders below a home, with a managed settings directory
// beside the home. Each folder above the root holds settings a controller reads for a step's stamp.
// The managed directory lies outside the roots. The home's .claude/agents links into a store outside every allowed directory,
// as home-manager links it into the nix store, and the root holds a link out of it.
type readAboveRootsFixture struct {
	agent   *Agent
	home    string
	mid     string // the folder between home and the root
	root    string
	managed string
	store   string // the folder the home's .claude/agents links to
}

// startReadAboveRoots makes the folders of a readAboveRootsFixture, with a settings file in each .claude and in the
// managed directory, and a private file beside each, and returns an Agent over them.
func startReadAboveRoots(t *testing.T) readAboveRootsFixture {
	t.Helper()
	base := t.TempDir()
	f := readAboveRootsFixture{
		home:    filepath.Join(base, "home"),
		mid:     filepath.Join(base, "home", "Personal"),
		root:    filepath.Join(base, "home", "Personal", "repos"),
		managed: filepath.Join(base, "etc", "claude-code"),
		store:   filepath.Join(base, "store", "agents"),
	}
	makeDirs(t, base, "home/.claude", "home/Personal/.claude", "home/Personal/repos", "etc/claude-code/.claude/agents",
		"store/agents")
	for path, data := range map[string]string{
		filepath.Join(f.home, ".claude", "settings.json"):                    "{}",
		filepath.Join(f.mid, ".claude", "settings.local.json"):               "{}",
		filepath.Join(f.managed, "managed-settings.json"):                    "{}",
		filepath.Join(f.managed, ".claude", "agents", "planner.md"):          "agent",
		filepath.Join(f.home, "private"):                                     "secret",
		filepath.Join(f.mid, "private"):                                      "secret",
		filepath.Join(filepath.Dir(f.managed), "elsewhere-managed-settings"): "secret",
		filepath.Join(f.store, "planner.md"):                                 "agent",
		filepath.Join(filepath.Dir(f.store), "private"):                      "secret",
		filepath.Join(base, "outside"):                                       "secret",
	} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		filepath.Join(f.home, ".claude", "agents"): f.store,
		filepath.Join(f.root, "escape"):            filepath.Join(base, "outside"),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	local, _ := nodeLocal(t)
	agent, err := NewAgent(AgentConfig{Holders: local, Roots: []string{f.root}})
	if err != nil {
		t.Fatal(err)
	}
	f.agent = agent
	return f
}

// TestNodeV2OpsReadsClaudeSettingsAboveRoots shows that the read-only file ops may name what Claude Code reads for a
// process under the agent's root: each folder above the root, to stat or resolve; anything in such a folder's .claude,
// including through a link that leads out of every allowed directory.
func TestNodeV2OpsReadsClaudeSettingsAboveRoots(t *testing.T) {
	f := startReadAboveRoots(t)
	for _, spec := range []*fleetv1.FileSpec{
		{Operation: fileOpEvalSymlinks, Path: f.home},
		{Operation: fileOpStat, Path: f.home},
		{Operation: fileOpLstat, Path: f.mid},
		{Operation: fileOpLstat, Path: filepath.Join(f.home, ".claude", "settings.json")},
		{Operation: fileOpRead, Path: filepath.Join(f.home, ".claude", "settings.json")},
		{Operation: fileOpRead, Path: filepath.Join(f.mid, ".claude", "settings.local.json")},
		{Operation: fileOpReadDir, Path: filepath.Join(f.mid, ".claude")},
		{Operation: fileOpStat, Path: filepath.Join(f.mid, ".claude", "agents")},
		{Operation: fileOpEvalSymlinks, Path: filepath.Join(f.home, ".claude", "agents")},
		{Operation: fileOpReadDir, Path: filepath.Join(f.home, ".claude", "agents")},
		{Operation: fileOpStat, Path: filepath.Join(f.home, ".claude", "agents", "planner.md")},
		{Operation: fileOpRead, Path: filepath.Join(f.home, ".claude", "agents", "planner.md")},
	} {
		t.Run(spec.GetOperation().String()+" "+spec.GetPath()+spec.GetRoot(), func(t *testing.T) {
			if res := v2File(t, f.agent, spec); !res.GetOk() {
				t.Fatalf("%s answered %v, want ok", spec.GetOperation(), res)
			}
		})
	}
}

// TestNodeV2OpsRefusesAboveRootsBeyondClaudeSettings shows what stays refused above the agent's root: reading or listing
// a folder above it, or a file in one outside its .claude, reading in or beside the managed directory, reading the store a
// .claude links to by its own name, a ".." that climbs out of a .claude through its link, a read through a link out of
// the root, and every op that writes, in a .claude above the root or in the managed directory alike. Nothing a refused
// write names is made.
func TestNodeV2OpsRefusesAboveRootsBeyondClaudeSettings(t *testing.T) {
	f := startReadAboveRoots(t)
	for _, spec := range []*fleetv1.FileSpec{
		{Operation: fileOpReadDir, Path: f.home},
		{Operation: fileOpReadDir, Path: f.mid},
		{Operation: fileOpRead, Path: filepath.Join(f.home, "private")},
		{Operation: fileOpStat, Path: filepath.Join(f.mid, "private")},
		{Operation: fileOpReadRooted, Root: f.home, Name: "private"},
		{Operation: fileOpRead, Path: filepath.Join(f.managed, "managed-settings.json")},
		{Operation: fileOpReadDir, Path: filepath.Join(f.managed, ".claude", "agents")},
		{Operation: fileOpReadRooted, Root: filepath.Join(f.managed, ".claude", "agents"), Name: "planner.md"},
		{Operation: fileOpRead, Path: filepath.Join(filepath.Dir(f.managed), "elsewhere-managed-settings")},
		{Operation: fileOpRead, Path: filepath.Join(f.store, "planner.md")},
		{Operation: fileOpRead, Path: filepath.Join(f.home, ".claude", "agents") + "/../private"},
		{Operation: fileOpRead, Path: filepath.Join(f.root, "escape")},
	} {
		t.Run(spec.GetOperation().String()+" "+spec.GetPath()+spec.GetRoot(), func(t *testing.T) {
			v2Refused(t, v2File(t, f.agent, spec))
		})
	}
	for _, path := range []string{
		filepath.Join(f.home, ".claude", "made.json"),
		filepath.Join(f.mid, ".claude", "made.json"),
		filepath.Join(f.managed, "made.json"),
	} {
		t.Run("write "+path, func(t *testing.T) {
			v2Refused(
				t,
				v2File(
					t,
					f.agent,
					&fleetv1.FileSpec{Operation: fileOpWrite, Path: path, Data: []byte("x"), Perm: 0o600},
				),
			)
			v2Absent(t, path)
		})
		t.Run("mkdir-all "+path, func(t *testing.T) {
			v2Refused(t, v2File(t, f.agent, &fleetv1.FileSpec{Operation: fileOpMkdirAll, Path: path, Perm: 0o700}))
			v2Absent(t, path)
		})
	}
	settings := filepath.Join(f.mid, ".claude", "settings.local.json")
	v2Refused(t, v2File(t, f.agent, &fleetv1.FileSpec{Operation: fileOpRemove, Path: settings}))
	if _, err := os.Stat(settings); err != nil {
		t.Fatalf("refused remove took %s: %v", settings, err)
	}
}

// TestFleetR9_RootedLimit shows the bounded rooted read through the agent's node fixture: a zero limit and an exact limit
// both read the whole file, a larger file fails without returning its bytes, a symlink is answered as not regular, and a
// root the agent does not allow is refused with a limit as without one.
func TestFleetR9_RootedLimit(t *testing.T) {
	f := startReadAboveRoots(t)
	const contents = "contents"
	if err := os.WriteFile(filepath.Join(f.root, "file"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("file", filepath.Join(f.root, "link")); err != nil {
		t.Fatal(err)
	}
	rooted := func(root, name string, limit uint32) *fleetv1.FileSpec {
		return &fleetv1.FileSpec{Operation: fileOpReadRooted, Root: root, Name: name, MaxBytes: limit}
	}

	for _, limit := range []uint32{0, uint32(len(contents))} {
		res := v2File(t, f.agent, rooted(f.root, "file", limit))
		if !res.GetOk() || string(res.GetFile().GetData()) != contents {
			t.Fatalf("a limit of %d answered %v, want the whole file", limit, res)
		}
	}

	over := v2File(t, f.agent, rooted(f.root, "file", uint32(len(contents))-1))
	if over.GetOk() || len(over.GetFile().GetData()) != 0 || strings.Contains(over.GetDetail(), contents) {
		t.Fatalf("an overflowing file answered %v, want a failure that returns no bytes", over)
	}

	link := v2File(t, f.agent, rooted(f.root, "link", uint32(len(contents))))
	if link.GetFile().GetError() != fleetv1.FileErrno_FILE_ERRNO_NOT_REGULAR || len(link.GetFile().GetData()) != 0 {
		t.Fatalf("a symlink answered %v, want NOT_REGULAR and no bytes", link)
	}

	for _, spec := range []*fleetv1.FileSpec{
		rooted(f.managed, "managed-settings.json", 64),
		rooted(f.home, "private", 64),
	} {
		v2Refused(t, v2File(t, f.agent, spec))
	}
}
