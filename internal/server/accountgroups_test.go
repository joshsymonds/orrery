package server_test

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// groupColourRefusal is the message serve answers a colour outside the six a group may have with.
const groupColourRefusal = "colour: want blue, teal, green, lavender, maroon or rosewater"

// groupOrderRefusal is the message serve answers an order that does not name every group exactly once with.
const groupOrderRefusal = "ids: want every group once and no other"

// newAccountGroupsHarness is newAccountsHarness over a store file whose path the test keeps, so the test can write the
// directory pins and the default account, which have no writer yet. It returns the clients, and the path of the store.
func newAccountGroupsHarness(t *testing.T) (accountsHarness, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close store: %v", err)
		}
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	accounts := &enginehost.Accounts{
		Store: st,
		Now:   func() time.Time { return time.Unix(accountsEngineTime, 0) },
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- enginehost.ServeWith(ctx, ln, enginehost.ServeConfig{Accounts: accounts}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ServeWith: %v", err)
		}
	})
	engine := enginev1connect.NewAccountsClient(http.DefaultClient, "http://"+ln.Addr().String())

	handler, err := server.New(server.Config{
		Logins:          []string{allowedLogin},
		Tmux:            newTmuxClient(t),
		Push:            newPushStore(t),
		Sessions:        store.NewReader(path),
		AccountCommands: engine,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	httpClient := &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}
	return accountsHarness{
		Accounts: orreryv1connect.NewAccountsClient(httpClient, srv.URL),
		Routes:   orreryv1connect.NewRoutesClient(httpClient, srv.URL),
		Engine:   engine,
		Store:    st,
	}, path
}

// openStoreFile opens the store file at path through a connection of the test's own, closed when the test ends.
func openStoreFile(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open store file: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store file: %v", err)
		}
	})
	return db
}

// putPinRow writes a pin of dir to account into the store file at path, as the pins write will.
func putPinRow(t *testing.T, path, dir, account string) {
	t.Helper()
	_, err := pgtest.ExecContext(t.Context(), openStoreFile(t, path),
		`INSERT INTO account_pins (dir, account, created) VALUES ($1, $2, $3)`, dir, account, accountsEngineTime)
	if err != nil {
		t.Fatalf("put pin of %s: %v", dir, err)
	}
}

// setDefaultRow makes account the default account in the store file at path, as the default write will.
func setDefaultRow(t *testing.T, path, account string) {
	t.Helper()
	_, err := pgtest.ExecContext(
		t.Context(),
		openStoreFile(t, path),
		`INSERT INTO account_default (id, account) VALUES (1, $1) ON CONFLICT (id) DO UPDATE SET account=excluded.account`,
		account,
	)
	if err != nil {
		t.Fatalf("set default account %s: %v", account, err)
	}
}

// pinAccounts returns the account each pin in the store file at path holds, keyed by directory.
func pinAccounts(t *testing.T, path string) map[string]string {
	t.Helper()
	rows, err := openStoreFile(t, path).QueryContext(t.Context(), `SELECT dir, account FROM account_pins`)
	if err != nil {
		t.Fatalf("read pins: %v", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			t.Errorf("close pin rows: %v", closeErr)
		}
	}()
	pins := make(map[string]string)
	for rows.Next() {
		var dir, account string
		if err := rows.Scan(&dir, &account); err != nil {
			t.Fatalf("scan pin: %v", err)
		}
		pins[dir] = account
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read pins: %v", err)
	}
	return pins
}

// addGroupOf adds a group named name with colour through h's Accounts client and returns the group it answers.
func addGroupOf(t *testing.T, h accountsHarness, name, colour string) *orreryv1.AccountGroup {
	t.Helper()
	added, err := h.Accounts.AddGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsAddGroupRequest{
		Name: name, Colour: colour,
	}))
	if err != nil {
		t.Fatalf("AddGroup %s: %v", name, err)
	}
	group := added.Msg.GetGroup()
	if group.GetId() == "" || group.GetName() != name || group.GetColour() != colour {
		t.Fatalf("AddGroup answered %v, want the group %s in %s", group, name, colour)
	}
	return group
}

// addAccountOf adds the subscription account named by the lower-case word, and returns its id.
func addAccountOf(t *testing.T, h accountsHarness, word string) string {
	t.Helper()
	added, err := h.Accounts.Add(t.Context(), connect.NewRequest(&orreryv1.AccountsAddRequest{
		Name: "Synthetic " + word, Provider: "anthropic", Plan: "synthetic-plan",
		Token: "sk-ant-oat01-synthetic-" + word,
	}))
	if err != nil {
		t.Fatalf("Add %s: %v", word, err)
	}
	return added.Msg.GetAccount().GetId()
}

// wantGroups fails t unless got holds exactly the groups want, in order.
func wantGroups(t *testing.T, where string, got []*orreryv1.AccountGroup, want ...*orreryv1.AccountGroup) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", where, got, want)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("%s = %v, want %v", where, got, want)
		}
	}
}

// accountsByID returns the accounts the List answers, keyed by id, and fails t unless there are want of them.
func accountsByID(t *testing.T, h accountsHarness, want int) map[string]*orreryv1.Account {
	t.Helper()
	listed := listAccountsOf(t, h).GetAccounts()
	if len(listed) != want {
		t.Fatalf("List answered %d accounts, want %d", len(listed), want)
	}
	byID := make(map[string]*orreryv1.Account, len(listed))
	for _, account := range listed {
		byID[account.GetId()] = account
	}
	return byID
}

// wantGroupRefusal fails t unless err is a connect error with code and message.
func wantGroupRefusal(t *testing.T, where string, err error, code connect.Code, message string) {
	t.Helper()
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) {
		t.Fatalf("%s: err = %v, want a connect error", where, err)
	}
	if connectErr.Code() != code || connectErr.Message() != message {
		t.Fatalf("%s: err = %v, want %v %q", where, err, code, message)
	}
}

// sameListing fails t unless the List answers now what it answered as before, so a refused call left the store as it
// was.
func sameListing(t *testing.T, h accountsHarness, before *orreryv1.AccountsListResponse) {
	t.Helper()
	if now := listAccountsOf(t, h); !proto.Equal(now, before) {
		t.Fatalf("a refused call changed the store: List answers %v, was %v", now, before)
	}
}

func TestAccountGroupAddThroughServe(t *testing.T) {
	t.Parallel()
	h, _ := newAccountGroupsHarness(t)
	work := addGroupOf(t, h, "Synthetic work", "blue")
	home := addGroupOf(t, h, "Synthetic home", "teal")
	lab := addGroupOf(t, h, "Synthetic lab", "blue")
	wantGroups(t, "List groups", listAccountsOf(t, h).GetGroups(), work, home, lab)

	padded, err := h.Accounts.AddGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsAddGroupRequest{
		Name: "  Synthetic padded  ", Colour: "maroon",
	}))
	if err != nil {
		t.Fatalf("AddGroup with a padded name: %v", err)
	}
	if got := padded.Msg.GetGroup().GetName(); got != "Synthetic padded" {
		t.Fatalf("AddGroup stored the padded name as %q, want it trimmed to %q", got, "Synthetic padded")
	}

	before := listAccountsOf(t, h)
	_, err = h.Accounts.AddGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsAddGroupRequest{
		Name: "", Colour: "green",
	}))
	wantGroupRefusal(t, "AddGroup without a name", err, connect.CodeInvalidArgument, "name: empty")
	sameListing(t, h, before)

	_, err = h.Accounts.AddGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsAddGroupRequest{
		Name: "Synthetic work", Colour: "rosewater",
	}))
	wantGroupRefusal(t, "AddGroup with a name another group has", err, connect.CodeInvalidArgument,
		`name: group "Synthetic work" has it`)
	sameListing(t, h, before)

	_, err = h.Accounts.AddGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsAddGroupRequest{
		Name: "synthetic WORK", Colour: "rosewater",
	}))
	wantGroupRefusal(t, "AddGroup with a name another group has in other case", err, connect.CodeInvalidArgument,
		`name: group "Synthetic work" has it`)
	sameListing(t, h, before)

	_, err = h.Accounts.AddGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsAddGroupRequest{
		Name: "Synthetic other", Colour: "crimson",
	}))
	wantGroupRefusal(t, "AddGroup with a colour outside the palette", err, connect.CodeInvalidArgument,
		groupColourRefusal)
	sameListing(t, h, before)
}

func TestAccountGroupRenameAndRecolourThroughServe(t *testing.T) {
	t.Parallel()
	h, _ := newAccountGroupsHarness(t)
	work := addGroupOf(t, h, "Synthetic work", "blue")
	home := addGroupOf(t, h, "Synthetic home", "teal")

	renamed, err := h.Accounts.RenameGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsRenameGroupRequest{
		Id: work.GetId(), Name: "Synthetic office",
	}))
	if err != nil {
		t.Fatalf("RenameGroup: %v", err)
	}
	office := &orreryv1.AccountGroup{Id: work.GetId(), Name: "Synthetic office", Colour: "blue"}
	wantGroups(t, "RenameGroup answer", []*orreryv1.AccountGroup{renamed.Msg.GetGroup()}, office)

	recoloured, err := h.Accounts.RecolourGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsRecolourGroupRequest{
		Id: work.GetId(), Colour: "lavender",
	}))
	if err != nil {
		t.Fatalf("RecolourGroup: %v", err)
	}
	office.Colour = "lavender"
	wantGroups(t, "RecolourGroup answer", []*orreryv1.AccountGroup{recoloured.Msg.GetGroup()}, office)
	wantGroups(t, "List groups", listAccountsOf(t, h).GetGroups(), office, home)

	before := listAccountsOf(t, h)
	_, err = h.Accounts.RenameGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsRenameGroupRequest{
		Id: work.GetId(), Name: "",
	}))
	wantGroupRefusal(t, "RenameGroup to an empty name", err, connect.CodeInvalidArgument, "name: empty")
	sameListing(t, h, before)

	_, err = h.Accounts.RenameGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsRenameGroupRequest{
		Id: work.GetId(), Name: "Synthetic home",
	}))
	wantGroupRefusal(t, "RenameGroup to a name another group has", err, connect.CodeInvalidArgument,
		`name: group "Synthetic home" has it`)
	sameListing(t, h, before)

	_, err = h.Accounts.RenameGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsRenameGroupRequest{
		Id: home.GetId(), Name: "synthetic OFFICE",
	}))
	wantGroupRefusal(t, "RenameGroup to a name another group has in other case", err, connect.CodeInvalidArgument,
		`name: group "Synthetic office" has it`)
	sameListing(t, h, before)

	_, err = h.Accounts.RenameGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsRenameGroupRequest{
		Id: "grp-unknown", Name: "Synthetic rest",
	}))
	wantGroupRefusal(t, "RenameGroup of an unknown group", err, connect.CodeNotFound, "group: unknown id")
	sameListing(t, h, before)

	_, err = h.Accounts.RecolourGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsRecolourGroupRequest{
		Id: work.GetId(), Colour: "crimson",
	}))
	wantGroupRefusal(t, "RecolourGroup to a colour outside the palette", err, connect.CodeInvalidArgument,
		groupColourRefusal)
	sameListing(t, h, before)

	_, err = h.Accounts.RecolourGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsRecolourGroupRequest{
		Id: "grp-unknown", Colour: "teal",
	}))
	wantGroupRefusal(t, "RecolourGroup of an unknown group", err, connect.CodeNotFound, "group: unknown id")
	sameListing(t, h, before)
}

func TestAccountGroupOrderThroughServe(t *testing.T) {
	t.Parallel()
	h, _ := newAccountGroupsHarness(t)
	work := addGroupOf(t, h, "Synthetic work", "blue")
	home := addGroupOf(t, h, "Synthetic home", "teal")
	lab := addGroupOf(t, h, "Synthetic lab", "green")

	ordered, err := h.Accounts.OrderGroups(t.Context(), connect.NewRequest(&orreryv1.AccountsOrderGroupsRequest{
		Ids: []string{lab.GetId(), work.GetId(), home.GetId()},
	}))
	if err != nil {
		t.Fatalf("OrderGroups: %v", err)
	}
	wantGroups(t, "OrderGroups answer", ordered.Msg.GetGroups(), lab, work, home)
	wantGroups(t, "List groups", listAccountsOf(t, h).GetGroups(), lab, work, home)

	before := listAccountsOf(t, h)
	refusals := []struct {
		where string
		ids   []string
	}{
		{"OrderGroups missing a group", []string{lab.GetId(), work.GetId()}},
		{"OrderGroups naming a group twice", []string{lab.GetId(), lab.GetId(), work.GetId()}},
		{"OrderGroups naming an unknown group", []string{lab.GetId(), work.GetId(), "grp-unknown"}},
		{"OrderGroups naming more than every group", []string{lab.GetId(), work.GetId(), home.GetId(), "grp-unknown"}},
		{"OrderGroups with no ids", nil},
	}
	for _, tc := range refusals {
		_, err = h.Accounts.OrderGroups(t.Context(), connect.NewRequest(&orreryv1.AccountsOrderGroupsRequest{
			Ids: tc.ids,
		}))
		wantGroupRefusal(t, tc.where, err, connect.CodeInvalidArgument, groupOrderRefusal)
		sameListing(t, h, before)
	}
}

func TestAccountGroupSetThroughServe(t *testing.T) {
	t.Parallel()
	h, _ := newAccountGroupsHarness(t)
	alpha := addAccountOf(t, h, "alpha")
	beta := addAccountOf(t, h, "beta")
	work := addGroupOf(t, h, "Synthetic work", "blue")

	set, err := h.Accounts.SetGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsSetGroupRequest{
		Account: alpha, Group: work.GetId(),
	}))
	if err != nil {
		t.Fatalf("SetGroup: %v", err)
	}
	if got := set.Msg.GetAccount(); got.GetId() != alpha || got.GetGroup() != work.GetId() {
		t.Fatalf("SetGroup answered account %v, want %s in group %s", got, alpha, work.GetId())
	}
	byID := accountsByID(t, h, 2)
	if byID[alpha].GetGroup() != work.GetId() || byID[beta].GetGroup() != "" {
		t.Fatalf("List answered alpha in %q and beta in %q, want alpha in the group and beta in none",
			byID[alpha].GetGroup(), byID[beta].GetGroup())
	}

	cleared, err := h.Accounts.SetGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsSetGroupRequest{
		Account: alpha, Group: "",
	}))
	if err != nil {
		t.Fatalf("SetGroup to clear: %v", err)
	}
	if got := cleared.Msg.GetAccount(); got.GetId() != alpha || got.GetGroup() != "" {
		t.Fatalf("SetGroup to clear answered account %v, want %s in no group", got, alpha)
	}
	if got := accountsByID(t, h, 2)[alpha].GetGroup(); got != "" {
		t.Fatalf("List after clearing answered alpha in %q, want none", got)
	}

	if _, err = h.Accounts.SetGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsSetGroupRequest{
		Account: alpha, Group: work.GetId(),
	})); err != nil {
		t.Fatalf("SetGroup again: %v", err)
	}
	before := listAccountsOf(t, h)
	_, err = h.Accounts.SetGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsSetGroupRequest{
		Account: "acct-unknown", Group: work.GetId(),
	}))
	wantGroupRefusal(t, "SetGroup of an unknown account", err, connect.CodeNotFound, "account: unknown id")
	sameListing(t, h, before)

	_, err = h.Accounts.SetGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsSetGroupRequest{
		Account: beta, Group: "grp-unknown",
	}))
	wantGroupRefusal(t, "SetGroup into an unknown group", err, connect.CodeNotFound, "group: unknown id")
	sameListing(t, h, before)
}

func TestAccountGroupRemoveThroughServe(t *testing.T) {
	t.Parallel()
	h, path := newAccountGroupsHarness(t)
	alpha := addAccountOf(t, h, "alpha")
	beta := addAccountOf(t, h, "beta")
	gamma := addAccountOf(t, h, "gamma")
	work := addGroupOf(t, h, "Synthetic work", "blue")
	home := addGroupOf(t, h, "Synthetic home", "teal")
	for _, move := range []struct{ account, group string }{{alpha, work.GetId()}, {beta, home.GetId()}} {
		if _, err := h.Accounts.SetGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsSetGroupRequest{
			Account: move.account, Group: move.group,
		})); err != nil {
			t.Fatalf("SetGroup %s: %v", move.account, err)
		}
	}
	putPinRow(t, path, "/synthetic/alpha", alpha)
	putPinRow(t, path, "/synthetic/beta", beta)
	setDefaultRow(t, path, gamma)

	if _, err := h.Accounts.RemoveGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsRemoveGroupRequest{
		Id: work.GetId(),
	})); err != nil {
		t.Fatalf("RemoveGroup: %v", err)
	}
	wantGroups(t, "List groups", listAccountsOf(t, h).GetGroups(), home)
	byID := accountsByID(t, h, 3)
	if byID[alpha].GetGroup() != "" || byID[beta].GetGroup() != home.GetId() {
		t.Fatalf("List after RemoveGroup answered alpha in %q and beta in %q, want alpha in none and beta in %s",
			byID[alpha].GetGroup(), byID[beta].GetGroup(), home.GetId())
	}
	wantPins := map[string]string{"/synthetic/alpha": alpha, "/synthetic/beta": beta}
	if pins := pinAccounts(t, path); !maps.Equal(pins, wantPins) {
		t.Fatalf("pins after RemoveGroup = %v, want %v", pins, wantPins)
	}
	if got := listAccountsOf(t, h).GetDefaultAccount(); got != gamma {
		t.Fatalf("default after RemoveGroup = %q, want %q", got, gamma)
	}

	before := listAccountsOf(t, h)
	_, err := h.Accounts.RemoveGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsRemoveGroupRequest{
		Id: work.GetId(),
	}))
	wantGroupRefusal(t, "RemoveGroup of a group already removed", err, connect.CodeNotFound, "group: unknown id")
	sameListing(t, h, before)
}

func TestAccountGroupListThroughServe(t *testing.T) {
	t.Parallel()
	h, path := newAccountGroupsHarness(t)
	alpha := addAccountOf(t, h, "alpha")
	beta := addAccountOf(t, h, "beta")
	gamma := addAccountOf(t, h, "gamma")
	work := addGroupOf(t, h, "Synthetic work", "blue")
	home := addGroupOf(t, h, "Synthetic home", "teal")
	lab := addGroupOf(t, h, "Synthetic lab", "blue")
	if _, err := h.Accounts.OrderGroups(t.Context(), connect.NewRequest(&orreryv1.AccountsOrderGroupsRequest{
		Ids: []string{lab.GetId(), work.GetId(), home.GetId()},
	})); err != nil {
		t.Fatalf("OrderGroups: %v", err)
	}
	for _, move := range []struct{ account, group string }{{alpha, work.GetId()}, {beta, lab.GetId()}} {
		if _, err := h.Accounts.SetGroup(t.Context(), connect.NewRequest(&orreryv1.AccountsSetGroupRequest{
			Account: move.account, Group: move.group,
		})); err != nil {
			t.Fatalf("SetGroup %s: %v", move.account, err)
		}
	}
	if got := listAccountsOf(t, h).GetDefaultAccount(); got != "" {
		t.Fatalf("default before one is set = %q, want none", got)
	}
	setDefaultRow(t, path, beta)

	listed := listAccountsOf(t, h)
	wantGroups(t, "List groups", listed.GetGroups(), lab, work, home)
	byID := accountsByID(t, h, 3)
	want := map[string]string{alpha: work.GetId(), beta: lab.GetId(), gamma: ""}
	for id, group := range want {
		if byID[id].GetGroup() != group {
			t.Fatalf("List answered account %s in %q, want %q", id, byID[id].GetGroup(), group)
		}
	}
	if got := listed.GetDefaultAccount(); got != beta {
		t.Fatalf("List answered default %q, want %q", got, beta)
	}
}
