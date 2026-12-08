package magnumfixtures

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// writeBinaryEnv names the environment variable that makes TestMagnumFixturesBinary write each binary fixture, as `just
// magnum-fixtures` runs it, in place of checking it.
const writeBinaryEnv = "ORRERY_WRITE_MAGNUM_BINPB"

// repoRoot is the repository, relative to this package, where the converter and the wireframe are.
const repoRoot = "../.."

// orreryPrefix is the package of the messages that have a binary beside them.
const orreryPrefix = "orrery.v1."

// The fixtures the decode test reads by name.
const (
	everydayFile     = "field_everyday.json"
	needsFile        = "field_needs.json"
	inFlightFile     = "field_in_flight.json"
	readyFile        = "field_ready_proposal.json"
	scaleFile        = "field_scale.json"
	accountsFile     = "blueprint_record_accounts_round9.json"
	hostsPushFile    = "blueprint_record_hosts_push.json"
	hostCapacityFile = "blueprint_record_host_capacity.json"
	cfPlanetFile     = "blueprint_record_cf_planet.json"
	cfFlightFile     = "blueprint_record_cf_flight.json"
	cfMoonsFile      = "blueprint_record_cf_moons.json"
	scLinkFile       = "blueprint_record_sc_link.json"
)

// TestMagnumFixturesFreshConversion checks that the committed protojson is what the converter makes from the round 11
// wireframe now: it converts into a temporary directory, and every JSON fixture there is committed, byte for byte, and no
// committed JSON fixture is one the conversion no longer makes.
func TestMagnumFixturesFreshConversion(t *testing.T) {
	out := t.TempDir()
	cmd := exec.Command("node", "scripts/magnum-fixtures.mjs", out)
	cmd.Dir = repoRoot
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("convert the round 11 wireframe: %v\n%s", err, output)
	}
	fresh := readJSONDir(t, out)
	committed := readJSONDir(t, filepath.Join(Root, "json"))
	for name, want := range fresh {
		got, ok := committed[name]
		switch {
		case !ok:
			t.Errorf("%s is not committed; run just magnum-fixtures", name)
		case !bytes.Equal(got, want):
			t.Errorf("%s differs from a fresh conversion of the wireframe; run just magnum-fixtures", name)
		}
	}
	for name := range committed {
		if _, ok := fresh[name]; !ok {
			t.Errorf("%s is committed but the conversion no longer makes it; run just magnum-fixtures", name)
		}
	}
	t.Logf("%d committed JSON fixtures equal a fresh conversion of the round 11 wireframe", len(fresh))
}

// TestMagnumFixturesBinary writes each orrery.v1 fixture beside it in protobuf binary, under ORRERY_WRITE_MAGNUM_BINPB=1,
// and otherwise checks that the committed binary equals a fresh deterministic encoding of the committed JSON.
func TestMagnumFixturesBinary(t *testing.T) {
	entries, err := Manifest(Root)
	if err != nil {
		t.Fatal(err)
	}
	write := os.Getenv(writeBinaryEnv) == "1"
	binDir := filepath.Join(Root, "binpb")
	if write {
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatalf("make %s: %v", binDir, err)
		}
	}
	var wanted []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Message, orreryPrefix) {
			continue
		}
		msgs, err := Decode(Root, e)
		if err != nil {
			t.Fatalf("decode %s: %v", e.File, err)
		}
		bin, err := Encode(msgs, e.Format == FormatStream)
		if err != nil {
			t.Fatalf("encode %s: %v", e.File, err)
		}
		path := BinaryPath(Root, e)
		wanted = append(wanted, filepath.Base(path))
		if write {
			if err := os.WriteFile(path, bin, 0o644); err != nil {
				t.Fatalf("write %s: %v", path, err)
			}
			continue
		}
		committed, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s: %v; run just magnum-fixtures", path, err)
			continue
		}
		if !bytes.Equal(committed, bin) {
			t.Errorf("%s differs from a fresh encoding of its JSON; run just magnum-fixtures", path)
		}
	}
	if write {
		removeStale(t, binDir, wanted)
	}
	t.Logf("%d orrery.v1 fixtures have binary beside them that equals a fresh encoding", len(wanted))
}

// TestMagnumFixturesDecode checks that each fixture decodes as the message its manifest names, and that the scenes the
// Magnum calls are built against are present: the everyday field, the needs scene, five epics in flight with one stalled,
// a ready proposal, the field at scale, the three real designs' blueprint records, and the sigil parts and codes.
func TestMagnumFixturesDecode(t *testing.T) {
	entries, err := Manifest(Root)
	if err != nil {
		t.Fatal(err)
	}
	decoded := map[string][]proto.Message{}
	for _, e := range entries {
		if e.Format == FormatProtojson || e.Format == FormatStream {
			msgs, err := Decode(Root, e)
			if err != nil {
				t.Errorf("%s does not decode as %s: %v", e.File, e.Message, err)
				continue
			}
			if len(msgs) == 0 {
				t.Errorf("%s holds no messages", e.File)
			}
			decoded[e.File] = msgs
		}
	}

	everyday := scene[*orreryv1.FieldGetResponse](t, decoded, everydayFile)
	conversations, designs, partCount := countKinds(everyday)
	if conversations != 10 || designs != 12 || partCount != 21 {
		t.Errorf(
			"the everyday field holds %d conversations, %d designs and %d parts; want 10, 12 and 21",
			conversations,
			designs,
			partCount,
		)
	}
	t.Logf(
		"everyday field: %d conversations, %d designs, %d parts, %d clusters",
		conversations,
		designs,
		partCount,
		len(everyday.GetClusters()),
	)

	needs := scene[*orreryv1.FieldGetResponse](t, decoded, needsFile)
	asking := pieces(needs, func(p *orreryv1.FieldPiece) bool {
		return p.GetState() == orreryv1.FieldPieceState_FIELD_PIECE_STATE_NEEDS_YOU
	})
	hasPart := slices.ContainsFunc(asking, func(p *orreryv1.FieldPiece) bool {
		return p.GetKind() == orreryv1.FieldPieceKind_FIELD_PIECE_KIND_PART && p.GetId() == "fleet-skew-engine"
	})
	if len(asking) != 2 || !hasPart {
		t.Errorf(
			"the needs scene has %v asking for him; want the part fleet-skew-engine and its conversation",
			pieceIDs(asking),
		)
	}
	t.Logf("needs scene: %v ask for him", pieceIDs(asking))

	inFlight := scene[*orreryv1.FieldGetResponse](t, decoded, inFlightFile)
	building := pieces(inFlight, func(p *orreryv1.FieldPiece) bool {
		return p.GetKind() == orreryv1.FieldPieceKind_FIELD_PIECE_KIND_PART &&
			(p.GetState() == orreryv1.FieldPieceState_FIELD_PIECE_STATE_BUILDING || p.GetState() == orreryv1.FieldPieceState_FIELD_PIECE_STATE_STALLED)
	})
	stalled := pieces(inFlight, func(p *orreryv1.FieldPiece) bool {
		return p.GetState() == orreryv1.FieldPieceState_FIELD_PIECE_STATE_STALLED
	})
	if len(building) != 5 || len(stalled) != 1 {
		t.Errorf(
			"the scene in flight has %v in flight with %v stalled; want five with one",
			pieceIDs(building),
			pieceIDs(stalled),
		)
	}
	t.Logf("in flight: %d epics in flight %v, %v stalled", len(building), pieceIDs(building), pieceIDs(stalled))

	ready := scene[*orreryv1.FieldGetResponse](t, decoded, readyFile)
	proposed := pieces(ready, func(p *orreryv1.FieldPiece) bool {
		return p.GetKind() == orreryv1.FieldPieceKind_FIELD_PIECE_KIND_PART &&
			p.GetState() == orreryv1.FieldPieceState_FIELD_PIECE_STATE_PROPOSED
	})
	if len(proposed) != 4 {
		t.Errorf("the ready proposal has %d proposed parts %v; want four", len(proposed), pieceIDs(proposed))
	}
	t.Logf("ready proposal: %d proposed parts %v", len(proposed), pieceIDs(proposed))

	atScale := scene[*orreryv1.FieldGetResponse](t, decoded, scaleFile)
	scaleConversations, scaleDesigns, _ := countKinds(atScale)
	if scaleConversations != 30 || scaleDesigns != 100 {
		t.Errorf(
			"the field at scale holds %d conversations and %d designs; want 30 and 100",
			scaleConversations,
			scaleDesigns,
		)
	}
	t.Logf("field at scale: %d conversations, %d designs", scaleConversations, scaleDesigns)

	for _, c := range []struct{ file, design string }{
		{accountsFile, "accounts-round9"},
		{hostsPushFile, "hosts-push"},
		{hostCapacityFile, "host-capacity"},
	} {
		record := scene[*orreryv1.BlueprintRecord](t, decoded, c.file)
		if record.GetDesign() != c.design || len(record.GetSheets()) == 0 || len(record.GetPins()) == 0 ||
			len(record.GetCaptures()) == 0 {
			t.Errorf("%s is not the record of %s with sheets, pins and captures", c.file, c.design)
		}
		t.Logf(
			"blueprint record %s: %d sheets, %d pins, %d captures",
			record.GetDesign(),
			len(record.GetSheets()),
			len(record.GetPins()),
			len(record.GetCaptures()),
		)
	}

	parts, err := SigilParts(Root)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := SigilCodes(Root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(parts, "tower") || !slices.Contains(codes, SigilCode{Code: "mars", Name: "Mars"}) {
		t.Errorf("the sigil parts (%d) lack the tower or the codes (%d) lack mars", len(parts), len(codes))
	}
	t.Logf("sigil parts: %d names; codes: %d names, mars among them", len(parts), len(codes))
}

// TestMagnumFixturesInventedDesigns decodes the seven designs' blueprint records, and checks what the invented designs
// are drawn with: cf-flight a measure with its histogram and steps, sc-link a scenario with its paths and one of them
// unchecked, cf-planet a goal with its question and an offer, a large pin with what it is seen by, and a world with its
// shapes. Round 9's title.context goes into the account band, and every record names its parts, numbered from 1.
func TestMagnumFixturesInventedDesigns(t *testing.T) {
	records := recordsOf(t,
		accountsFile, hostsPushFile, hostCapacityFile, cfPlanetFile, cfFlightFile, cfMoonsFile, scLinkFile)
	if len(records) != 7 {
		t.Fatalf("the record fixtures are the records of %d designs; want seven", len(records))
	}

	flight := records["cf-flight"]
	measured := slices.ContainsFunc(flight.GetSheets(), func(s *orreryv1.Sheet) bool {
		return s.GetMeasure() != nil && len(s.GetMeasure().GetHistogram()) > 0 && len(s.GetMeasure().GetSteps()) > 0
	})
	if !measured {
		t.Errorf("cf-flight has no measure with a histogram and steps")
	}

	sc := records["sc-link"]
	scenario := slices.ContainsFunc(sc.GetSheets(), func(s *orreryv1.Sheet) bool { return s.GetScenario() != nil })
	paths := regionsWith(sc, func(g *orreryv1.Region) bool { return g.GetPath() != nil })
	unchecked := regionsWith(sc, func(g *orreryv1.Region) bool { return g.GetUnchecked() })
	probeless := len(unchecked) == 1 && unchecked[0].GetPath() != nil && unchecked[0].GetPath().GetProbe() == ""
	if !scenario || len(paths) < 2 || !probeless {
		t.Errorf(
			"sc-link: scenario %t with %d paths; want a scenario, paths, one unchecked, no probe",
			scenario,
			len(paths),
		)
	}

	planet := records["cf-planet"]
	goal := slices.ContainsFunc(planet.GetSheets(), func(s *orreryv1.Sheet) bool {
		return s.GetGoal().GetQuestion() != "" && len(s.GetGoal().GetOffers()) > 0
	})
	seen := slices.ContainsFunc(planet.GetPins(), func(p *orreryv1.BlueprintPin) bool {
		return p.GetLarge() && p.GetSeen() != ""
	})
	world := slices.ContainsFunc(planet.GetSheets(), func(s *orreryv1.Sheet) bool {
		return s.GetKind() == "world" && slices.ContainsFunc(s.GetRegions(), func(g *orreryv1.Region) bool {
			return g.GetShape() != nil
		})
	})
	if !goal || !seen || !world {
		t.Errorf("cf-planet: goal with an offer %t, large pin with seen %t, world with shapes %t", goal, seen, world)
	}

	titled := regionsWith(records["accounts-round9"], func(g *orreryv1.Region) bool {
		return g.GetKey() == "title.context"
	})
	if len(titled) != 1 || titled[0].GetGoesTo() != "moves into the account band" {
		t.Errorf("round 9's title.context does not go into the account band")
	}

	for design, record := range records {
		parts := record.GetParts()
		if len(parts) == 0 {
			t.Errorf("%s names no parts", design)
		}
		for i, p := range parts {
			if int(p.GetNumber()) != i+1 || p.GetTitle() == "" || p.GetShortTitle() == "" {
				t.Errorf(
					"%s part %d is numbered %d with title %q and short title %q; want its number %d and both titles",
					design,
					i,
					p.GetNumber(),
					p.GetTitle(),
					p.GetShortTitle(),
					i+1,
				)
			}
		}
	}
	t.Logf("%d designs' records decode; sc-link has %d paths, %d unchecked", len(records), len(paths), len(unchecked))
}

// recordsOf decodes the blueprint record each named fixture holds, keyed by its design, as the manifest names them.
func recordsOf(t *testing.T, files ...string) map[string]*orreryv1.BlueprintRecord {
	t.Helper()
	entries, err := Manifest(Root)
	if err != nil {
		t.Fatal(err)
	}
	records := map[string]*orreryv1.BlueprintRecord{}
	for _, file := range files {
		i := slices.IndexFunc(entries, func(e Entry) bool { return e.File == file })
		if i < 0 {
			t.Fatalf("the manifest names no %s", file)
		}
		msgs, err := Decode(Root, entries[i])
		if err != nil {
			t.Fatalf("decode %s: %v", file, err)
		}
		if len(msgs) != 1 {
			t.Fatalf("%s holds %d messages; want one", file, len(msgs))
		}
		record, ok := msgs[0].(*orreryv1.BlueprintRecord)
		if !ok {
			t.Fatalf("%s decodes as %T", file, msgs[0])
		}
		records[record.GetDesign()] = record
	}
	return records
}

// regionsWith returns the regions of a record's sheets that match.
func regionsWith(r *orreryv1.BlueprintRecord, match func(*orreryv1.Region) bool) []*orreryv1.Region {
	var out []*orreryv1.Region
	for _, s := range r.GetSheets() {
		for _, g := range s.GetRegions() {
			if match(g) {
				out = append(out, g)
			}
		}
	}
	return out
}

// pieceIDs names the pieces, in order, for a message.
func pieceIDs(ps []*orreryv1.FieldPiece) []string {
	ids := make([]string, 0, len(ps))
	for _, p := range ps {
		ids = append(ids, p.GetId())
	}
	return ids
}

// scene returns the one message a fixture holds, as the type the test expects, and fails the test for any other.
func scene[T proto.Message](t *testing.T, decoded map[string][]proto.Message, file string) T {
	t.Helper()
	msgs := decoded[file]
	if len(msgs) != 1 {
		t.Fatalf("%s holds %d messages; want one", file, len(msgs))
	}
	m, ok := msgs[0].(T)
	if !ok {
		t.Fatalf("%s decodes as %T", file, msgs[0])
	}
	return m
}

// pieces returns the pieces of a field that match.
func pieces(f *orreryv1.FieldGetResponse, match func(*orreryv1.FieldPiece) bool) []*orreryv1.FieldPiece {
	var out []*orreryv1.FieldPiece
	for _, p := range f.GetPieces() {
		if match(p) {
			out = append(out, p)
		}
	}
	return out
}

// countKinds counts a field's conversations, designs and parts.
func countKinds(f *orreryv1.FieldGetResponse) (conversations, designs, parts int) {
	for _, p := range f.GetPieces() {
		switch p.GetKind() {
		case orreryv1.FieldPieceKind_FIELD_PIECE_KIND_CONVERSATION:
			conversations++
		case orreryv1.FieldPieceKind_FIELD_PIECE_KIND_DESIGN:
			designs++
		case orreryv1.FieldPieceKind_FIELD_PIECE_KIND_PART:
			parts++
		case orreryv1.FieldPieceKind_FIELD_PIECE_KIND_UNSPECIFIED:
		}
	}
	return conversations, designs, parts
}

// readJSONDir reads every JSON file in dir, by name.
func readJSONDir(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	files := map[string][]byte{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		files[e.Name()] = b
	}
	return files
}

// removeStale removes the binaries in dir that no fixture makes any more.
func removeStale(t *testing.T, dir string, wanted []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".binpb") && !slices.Contains(wanted, e.Name()) {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				t.Fatalf("remove stale %s: %v", e.Name(), err)
			}
		}
	}
}
