package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/palette"
)

// Column widths of a member row, in cells: its name, state, holder, and command. The status column
// holds the word stopping.
const (
	poolNameWidth    = 16
	poolStateWidth   = 11
	poolStatusWidth  = 8
	poolHolderWidth  = 22
	poolCommandWidth = 20
)

// poolsUnavailable is the pools view's only line when the tree has no Pools client.
const poolsUnavailable = "pools unavailable"

// poolRow is one member row of the pools view: a member of a pool in use, or a hold on a member
// of no pool in use. host is the host whose pool the member belongs to: the pools of two hosts
// are two pools, so a member is named by its host and its name. heldSince is 0 when the member is
// not held.
type poolRow struct {
	host      string
	name      string
	state     string
	holder    *v1.PoolHolder
	heldSince int64
}

// id names the row's member among every row: its host and its name.
func (r poolRow) id() string {
	return r.host + " " + r.name
}

// memberStatus describes what keeps a member from being free: the word that names it, the color
// of the word, and the unix seconds it began. A free member has since 0.
type memberStatus struct {
	word  string
	color palette.Color
	since int64
}

// status returns what keeps the row's member from being free. A hold outranks a grant.
func (r poolRow) status() memberStatus {
	switch {
	case r.heldSince != 0:
		return memberStatus{word: "held", color: palette.Mauve, since: r.heldSince}
	case r.holder == nil:
		return memberStatus{word: "free", color: palette.Overlay0}
	case r.holder.GetStopping():
		return memberStatus{word: "stopping", color: palette.Peach, since: r.holder.GetSince()}
	default:
		return memberStatus{word: "granted", color: palette.Green, since: r.holder.GetSince()}
	}
}

// memberRow returns the row of a member of a pool in use on host.
func memberRow(host string, member *v1.PoolMemberStatus) poolRow {
	return poolRow{
		host:      host,
		name:      member.GetName(),
		state:     member.GetState(),
		holder:    member.GetHolder(),
		heldSince: member.GetHeldSince(),
	}
}

// holdRow returns the row of an owner hold on a member of no pool in use.
func holdRow(hold *v1.PoolHold) poolRow {
	return poolRow{host: hold.GetHost(), name: hold.GetMember(), heldSince: hold.GetSince()}
}

// outsideHolds returns the owner holds on members of no pool in use, grouped by host in the order
// Status first names each host, and in the order Status sends them within a host. A hold on a
// member of one host's pool in use is not outside, and a hold on the member of that name on
// another host is.
func (m model) outsideHolds() []*v1.PoolHold {
	inPool := make(map[string]bool)
	for _, pool := range m.poolStatus.GetPools() {
		for _, member := range pool.GetMembers() {
			inPool[memberRow(pool.GetHost(), member).id()] = true
		}
	}
	var holds []*v1.PoolHold
	for _, hold := range m.poolStatus.GetHolds() {
		if !inPool[holdRow(hold).id()] {
			holds = append(holds, hold)
		}
	}
	var hosts []string
	for _, hold := range holds {
		if !slices.Contains(hosts, hold.GetHost()) {
			hosts = append(hosts, hold.GetHost())
		}
	}
	slices.SortStableFunc(holds, func(a, b *v1.PoolHold) int {
		return slices.Index(hosts, a.GetHost()) - slices.Index(hosts, b.GetHost())
	})
	return holds
}

// poolRows returns the member rows in display order: the members of each pool in use in the
// order their pool declares them, then each hold outside every pool.
func (m model) poolRows() []poolRow {
	var rows []poolRow
	for _, pool := range m.poolStatus.GetPools() {
		for _, member := range pool.GetMembers() {
			rows = append(rows, memberRow(pool.GetHost(), member))
		}
	}
	for _, hold := range m.outsideHolds() {
		rows = append(rows, holdRow(hold))
	}
	return rows
}

// poolLocate returns the index in rows of the cursor: the row of the cursor's member when that
// member is still shown, else the cursor's index clamped to the last row. rows must not be empty.
func (m model) poolLocate(rows []poolRow) int {
	for i, row := range rows {
		if row.id() == m.poolCursorID {
			return i
		}
	}
	return min(m.poolCursor, len(rows)-1)
}

// poolsMove steps the pools cursor by step rows, clamped to the first and last member rows.
func (m model) poolsMove(step int) model {
	rows := m.poolRows()
	if len(rows) == 0 {
		return m
	}
	m.poolCursor = min(max(m.poolLocate(rows)+step, 0), len(rows)-1)
	m.poolCursorID = rows[m.poolCursor].id()
	return m
}

// poolsSync records where the pools cursor is after the rows changed, so that a later read can
// find its member again or clamp to the same place.
func (m model) poolsSync() model {
	if len(m.poolRows()) == 0 {
		m.poolCursor, m.poolCursorID = 0, ""
		return m
	}
	return m.poolsMove(0)
}

// loadPools reads the pools in use and the owner holds from the Pools client in a command. The
// read returns as a poolsMsg. It returns no command when the tree has no client, and none while
// a read it started has not answered: on a host, a read waits for a controller that cannot be
// reached, so a read for each tick would pile up there for as long as the controller is away.
func (m model) loadPools() (model, tea.Cmd) {
	if m.pools == nil || m.poolsReading {
		return m, nil
	}
	m.poolsReading = true
	pools := m.pools
	return m, func() tea.Msg { return readPools(pools) }
}

// readPools reads the pools in use and the owner holds from pools. The read is a poolsMsg.
func readPools(pools enginev1connect.PoolsClient) poolsMsg {
	resp, err := pools.Status(context.Background(), connect.NewRequest(&v1.PoolsStatusRequest{}))
	if err != nil {
		return poolsMsg{err: fmt.Errorf("pools status: %w", err)}
	}
	return poolsMsg{status: resp.Msg}
}

// holdMember holds the member under the pools cursor, or frees it when it is held. The call runs
// in a command. A successful call reads the pools again, so the view shows the change, and a
// failed call shows its error on the status line. It does nothing without a Pools client or a
// member row.
func (m model) holdMember() (model, tea.Cmd) {
	rows := m.poolRows()
	if m.pools == nil || len(rows) == 0 {
		return m, nil
	}
	row := rows[m.poolLocate(rows)]
	pools := m.pools
	m.actionErr = nil
	return m, func() tea.Msg {
		if err := setHold(pools, row); err != nil {
			return actionMsg{err: err}
		}
		return readPools(pools)
	}
}

// setHold frees row's member of its host when row is held, and holds it otherwise. Its error names
// the call that failed.
func setHold(pools enginev1connect.PoolsClient, row poolRow) error {
	ctx := context.Background()
	if row.heldSince != 0 {
		free := &v1.PoolsFreeRequest{Member: row.name, Host: row.host}
		if _, err := pools.Free(ctx, connect.NewRequest(free)); err != nil {
			return fmt.Errorf("pools free: %w", err)
		}
		return nil
	}
	hold := &v1.PoolsHoldRequest{Member: row.name, Host: row.host}
	if _, err := pools.Hold(ctx, connect.NewRequest(hold)); err != nil {
		return fmt.Errorf("pools hold: %w", err)
	}
	return nil
}

// reloadPools reads the pools while the pools view is shown, and nothing otherwise.
func (m model) reloadPools() (model, tea.Cmd) {
	if !m.poolsShown {
		return m, nil
	}
	return m.loadPools()
}

// poolsLoaded applies a read of the pools, after which the next read may start. A failed read
// keeps the rows it had and shows its error. A read that arrives after the pools view closed is
// dropped.
func (m model) poolsLoaded(msg poolsMsg) model {
	m.poolsReading = false
	if !m.poolsShown {
		return m
	}
	if msg.err != nil {
		m.poolsErr = msg.err
		return m
	}
	m.poolStatus, m.poolsErr = msg.status, nil
	return m.poolsSync()
}

// togglePools opens the pools view, or returns to the panes from it. Opening reads the pools.
// Either way the error of an earlier read is cleared.
func (m model) togglePools() (model, tea.Cmd) {
	m.poolsShown = !m.poolsShown
	m.poolsErr = nil
	if !m.poolsShown {
		return m, nil
	}
	return m.loadPools()
}

// poolLines renders the pools view: each pool in use with its host, its cap, its members, and its
// waiters, then the holds outside every pool, under the host they hold a member of. Without a
// Pools client it shows only that the view is unavailable.
func (m model) poolLines() []string {
	if m.pools == nil {
		return []string{poolsUnavailable}
	}
	if m.poolStatus == nil {
		return nil
	}
	rows := m.poolRows()
	cursor := ""
	if len(rows) > 0 {
		cursor = rows[m.poolLocate(rows)].id()
	}
	var lines []string
	for _, pool := range m.poolStatus.GetPools() {
		lines = append(lines, palette.Fg(palette.Mauve, pool.GetName())+"  "+
			palette.Fg(palette.Overlay0, fmt.Sprintf("on %s  cap %d", pool.GetHost(), pool.GetCap())))
		for _, member := range pool.GetMembers() {
			row := memberRow(pool.GetHost(), member)
			lines = append(lines, m.poolRowLine(row, row.id() == cursor))
		}
		if len(pool.GetWaiters()) > 0 {
			lines = append(lines, palette.Fg(palette.Overlay0, "  waiting"))
			for _, waiter := range pool.GetWaiters() {
				lines = append(lines, m.waiterLine(waiter))
			}
		}
	}
	holds := m.outsideHolds()
	for i, hold := range holds {
		row := holdRow(hold)
		if i == 0 || row.host != holds[i-1].GetHost() {
			lines = append(lines, palette.Fg(palette.Mauve, "holds")+"  "+
				palette.Fg(palette.Overlay0, "on "+row.host))
		}
		lines = append(lines, m.poolRowLine(row, row.id() == cursor))
	}
	if len(m.poolStatus.GetPools()) == 0 && len(holds) == 0 {
		lines = append(lines, "No pools in use.")
	}
	return lines
}

// poolRowLine formats one member row: cursor, name, state, status, holder, command, and since.
// The status word is colored from the palette, and the row under the cursor is drawn on the bar.
func (m model) poolRowLine(row poolRow, cursor bool) string {
	mark := "  "
	if cursor {
		mark = "> "
	}
	status := row.status()
	holder, command := unsetMark, unsetMark
	if row.holder != nil {
		holder = row.holder.GetProject()
		if argv := strings.Join(row.holder.GetCommand(), " "); argv != "" {
			command = argv
		}
	}
	line := mark +
		column(row.name, poolNameWidth, "") + " " +
		column(orUnset(row.state), poolStateWidth, palette.Overlay0) + " " +
		column(status.word, poolStatusWidth, status.color) + " " +
		column(holder, poolHolderWidth, "") + " " +
		column(command, poolCommandWidth, palette.Overlay0) + " " +
		m.age(status.since)
	if cursor {
		return m.bar(line)
	}
	return line
}

// waiterLine formats one request waiting for a pool: its place in line, project, command, count,
// and the age of its wait.
func (m model) waiterLine(waiter *v1.PoolWaiter) string {
	command := strings.Join(waiter.GetCommand(), " ")
	return fmt.Sprintf("    %d  %s %s count %d  %s",
		waiter.GetPosition(),
		column(waiter.GetProject(), poolHolderWidth, ""),
		column(orUnset(command), poolCommandWidth, palette.Overlay0),
		waiter.GetCount(),
		m.age(waiter.GetSince()))
}

// orUnset returns text, or unsetMark when text is empty.
func orUnset(text string) string {
	if text == "" {
		return unsetMark
	}
	return text
}
