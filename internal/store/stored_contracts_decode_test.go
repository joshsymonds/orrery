package store

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// storedContractBody is one invented contract body the test stores under key. keyed is true when the body holds one of
// the release step params that 59839a507 removed.
type storedContractBody struct {
	key   string
	body  string
	keyed bool
}

// storedContractBodies returns the invented bodies the test stores in each table: two that hold removed release step
// params, one with release steps that hold none, and one with no release steps. Each is the EpicContract in protobuf
// JSON.
func storedContractBodies() []storedContractBody {
	return []storedContractBody{
		{
			key:   "contract-pinned",
			keyed: true,
			body: `{"id":"contract-pinned","repository":"/work/alpha","title":"Alpha",` +
				`"care":"serious","approach":"Pin the flake and push main.","releaseSteps":[` +
				`{"step":"Push main","target":"origin","undo":"Revert the commit",` +
				`"kind":"push-main","params":{"branch":"main"}},` +
				`{"step":"Pin the flake","target":"~/flake","undo":"Pin the previous tag","kind":"pin-flake",` +
				`"params":{"branch":"main","prefix":"v","flake":"~/flake","input":"orrery",` +
				`"url":"github:joshsymonds/orrery/{tag}","units":["orrery-update.service"],"package":"orrery",` +
				`"nix":["nix","build",".#orrery"]}}],"releaseThen":"The flake is pinned."}`,
		},
		{
			key:   "contract-hosts",
			keyed: true,
			body: `{"id":"contract-hosts","repository":"/work/beta","title":"Beta",` +
				`"care":"limited","releaseSteps":[` +
				`{"step":"Tag the candidate","target":"origin","undo":"Delete the tag",` +
				`"kind":"tag","params":{"prefix":"v"}},` +
				`{"step":"Install on the hosts","target":"hosts","undo":"Remove the package","kind":"hosts",` +
				`"params":{"package":"orrery-agent","nix":["nix","build",".#agent"]}}]}`,
		},
		{
			key:   "contract-command",
			keyed: false,
			body: `{ "id": "contract-command", "repository": "/work/gamma", ` +
				`"title": "Gamma", "care": "limited", "releaseSteps": [ ` +
				`{"step":"Push main","target":"origin","undo":"Revert the commit",` +
				`"kind":"push-main","params":{"branch":"main"}}, ` +
				`{"step":"Run the deploy","target":"hosts","undo":"Run the rollback","kind":"command", ` +
				`"params":{"run":["sh","-c","rollback {candidate}"],` +
				`"check":["sh","-c","check {candidate}"],"on":"controller"}}, ` +
				`{"step":"Announce the release","target":"owner","undo":"","kind":""}]}`,
		},
		{
			key:   "contract-bare",
			keyed: false,
			body: `{"id":"contract-bare","repository":"/work/delta","title":"Delta",` +
				`"care":"limited","approach":"Nothing leaves the machine."}`,
		},
	}
}

// storedBodyTable is a table whose body column the migration strips. write stores one body under key, and read returns
// the body stored under key.
type storedBodyTable struct {
	name  string
	write func(t *testing.T, s *Store, key, body string)
	read  func(t *testing.T, s *Store, key string) string
}

// TestStoredContractsDecode checks that the migration 00210 leaves every stored contract body decoding strictly. A
// store at the version before it holds bodies with the removed release step params in contract versions, working
// copies and drafts, and bodies without them. Once the migration runs, each body with the params decodes strictly and
// reads as its original without them, each body without them is byte-identical, and the Down of the migration leaves
// the stripped bodies as they are.
func TestStoredContractsDecode(t *testing.T) {
	t.Parallel()
	tables := []storedBodyTable{
		{
			name: "contract versions",
			write: func(t *testing.T, s *Store, key, body string) {
				t.Helper()
				mustFixtureExec(t, s, `INSERT INTO contracts (id, created) VALUES (?, 1700000300)`, key)
				mustFixtureExec(t, s, `INSERT INTO contract_versions (contract, version, repository, title, care, body,
					decisions, open_decisions, words, writer, at, changed_rows, changed_sections)
					VALUES (?, 1, '/work/alpha', 'Alpha', 'serious', ?, '[]', 0, 'Store the contract', 'claude-writer',
					1700000300, '[]', '[]')`, key, body)
			},
			read: func(t *testing.T, s *Store, key string) string {
				t.Helper()
				return readStoredBody(t, s, `SELECT body FROM contract_versions WHERE contract = ?`, key)
			},
		},
		{
			name: "working copies",
			write: func(t *testing.T, s *Store, key, body string) {
				t.Helper()
				mustFixtureExec(t, s, `INSERT INTO contract_working
					(contract, version, body, decisions, writer, created, updated)
					VALUES (?, 1, ?, '[]', 'claude-writer', 1700000300, 1700000400)`, key, body)
			},
			read: func(t *testing.T, s *Store, key string) string {
				t.Helper()
				return readStoredBody(t, s, `SELECT body FROM contract_working WHERE contract = ?`, key)
			},
		},
		{
			name: "drafts",
			write: func(t *testing.T, s *Store, key, body string) {
				t.Helper()
				mustFixtureExec(t, s, `INSERT INTO contract_drafts
					(id, design, repository, title, body, decisions, words, writer, created, updated)
					VALUES (?, 'design-one', '/work/alpha', 'Alpha', ?, '[]', 'Store the draft',
					'claude-writer', 1700000300, 1700000400)`, key, body)
			},
			read: func(t *testing.T, s *Store, key string) string {
				t.Helper()
				return readStoredBody(t, s, `SELECT body FROM contract_drafts WHERE id = ?`, key)
			},
		},
	}
	for _, table := range tables {
		t.Run(table.name, func(t *testing.T) {
			t.Parallel()
			checkStoredBodies(t, table)
		})
	}
}

// stripVersion is the version of the migration this test checks.
const stripVersion = 210

// priorMigration returns the version of the newest migration below version: the version a store is at when version is
// the next migration it runs.
func priorMigration(t *testing.T, version int64) int64 {
	t.Helper()
	prior := int64(0)
	for v := range migrationNames(t) {
		if v < version && v > prior {
			prior = v
		}
	}
	if prior == 0 {
		t.Fatalf("no migration below version %d", version)
	}
	return prior
}

// checkStoredBodies runs the migration over the bodies table holds before it, and then its Down.
func checkStoredBodies(t *testing.T, table storedBodyTable) {
	t.Helper()
	ctx := context.Background()
	s, provider := storeAtVersion(t, priorMigration(t, stripVersion))
	bodies := storedContractBodies()
	for _, b := range bodies {
		table.write(t, s, b.key, b.body)
	}

	before := map[string]string{}
	for _, b := range bodies {
		stored := table.read(t, s, b.key)
		before[b.key] = stored
		if refused := strictDecode(stored) != nil; refused != b.keyed {
			t.Fatalf("%s %s before the migration: strict decode refused = %t, want %t",
				table.name, b.key, refused, b.keyed)
		}
	}

	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00210: %v", err)
	}
	stripped := map[string]string{}
	for _, b := range bodies {
		got := table.read(t, s, b.key)
		stripped[b.key] = got
		checkStrippedBody(t, table.name, b, before[b.key], got)
	}

	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("Down of 00210: %v", err)
	}
	for _, b := range bodies {
		got := table.read(t, s, b.key)
		if got != stripped[b.key] {
			t.Fatalf("%s %s after the Down = %s, want it left stripped as %s", table.name, b.key, got, stripped[b.key])
		}
		if err := strictDecode(got); err != nil {
			t.Fatalf("%s %s after the Down does not decode strictly: %v", table.name, b.key, err)
		}
		t.Logf("%s %s: after the Down the body is left stripped and decodes strictly", table.name, b.key)
	}
}

// checkStrippedBody checks one body after the migration: a body that held a removed param now decodes strictly and
// differs from its original only by the removed params, and a body that held none is byte-identical.
func checkStrippedBody(t *testing.T, table string, b storedContractBody, before, after string) {
	t.Helper()
	if !b.keyed {
		if after != before {
			t.Fatalf("%s %s without the removed params changed:\n%s\nwant\n%s", table, b.key, after, before)
		}
		if err := strictDecode(after); err != nil {
			t.Fatalf("%s %s without the removed params does not decode strictly: %v", table, b.key, err)
		}
		t.Logf("%s %s: no removed params, byte-identical, decodes strictly", table, b.key)
		return
	}
	if err := strictDecode(after); err != nil {
		t.Fatalf("%s %s after the migration does not decode strictly: %v", table, b.key, err)
	}
	if after == before {
		t.Fatalf("%s %s after the migration is still %s, want the removed params stripped", table, b.key, after)
	}
	if want, got := withoutRemovedParams(t, before), decodedDocument(t, after); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s %s after the migration = %v, want its original without the removed params %v",
			table, b.key, got, want)
	}
	t.Logf("%s %s: removed params stripped, decodes strictly, differs from the original only by those keys",
		table, b.key)
}

// strictDecode decodes body the way the decoders of enginehost, server and stage read a stored contract body: protojson
// into an EpicContract with DiscardUnknown off, so a key the message does not declare is an error. Those decoders are
// not called, since enginehost imports the store, and the test would import itself through them.
func strictDecode(body string) error {
	var contract v1.EpicContract
	return protojson.UnmarshalOptions{DiscardUnknown: false}.Unmarshal([]byte(body), &contract)
}

// decodedDocument returns body decoded as a JSON document.
func decodedDocument(t *testing.T, body string) any {
	t.Helper()
	var doc any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("decode %s as JSON: %v", body, err)
	}
	return doc
}

// withoutRemovedParams returns body decoded as a JSON document with the removed params deleted from the params of each
// of its release steps: the document the migration must leave.
func withoutRemovedParams(t *testing.T, body string) any {
	t.Helper()
	doc, ok := decodedDocument(t, body).(map[string]any)
	if !ok {
		t.Fatalf("body %s is not a JSON object", body)
	}
	steps, _ := doc["releaseSteps"].([]any)
	for _, raw := range steps {
		step, _ := raw.(map[string]any)
		params, _ := step["params"].(map[string]any)
		for _, key := range []string{"flake", "input", "url", "units", "package", "nix"} {
			delete(params, key)
		}
	}
	return doc
}

// readStoredBody returns the body query selects for key.
func readStoredBody(t *testing.T, s *Store, query, key string) string {
	t.Helper()
	var body string
	if err := s.db.DB.QueryRowContext(context.Background(), query, key).Scan(&body); err != nil {
		t.Fatalf("read stored body for %s: %v", key, err)
	}
	return body
}

// mustFixtureExec runs query with args as a fixture write, failing the test when it errors.
func mustFixtureExec(t *testing.T, s *Store, query string, args ...any) {
	t.Helper()
	if _, err := s.fixtureExec(context.Background(), query, args...); err != nil {
		t.Fatalf("fixture write %q: %v", query, err)
	}
}
