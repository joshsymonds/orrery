package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrMemberGranted reports that a member of a host is already held by a live grant, under any pool of that host.
// AddGrant returns it, wrapped with the member, and writes nothing.
var ErrMemberGranted = errors.New("member already granted")

// GrantMember is one member a grant holds, with the pool it was granted under and the host that pool's definition
// names. The pools of two hosts are two pools, so a member is named by its host and its name: the member of one name on
// two hosts is two members. A member stored before grant members named a host has the host its grant's pools give its
// pool (migration 00158_pool_hosts.sql).
type GrantMember struct {
	Host   string
	Pool   string
	Member string
}

// GrantRow is a live grant. ClientStart is the client's start time from /proc, which tells the client's process from
// another that later takes its pid. Pools is opaque JSON the caller writes. Command is the argv the client runs under
// the grant; a nil Command is stored as an empty array and reads back as an empty slice. Granted is stored at
// whole-second precision. Host is the host the grant was granted for, and an empty Host is the controller's own host.
// ClientHost is the host the grant's client process runs on. ClientPlaced is true when the row states a place:
// AddGrant always stores one, so a row it writes is placed, and a row stored before the place was kept reads back
// unplaced with the empty ClientHost. Kind is what the grant's request ran for, and KindStored is true when the row
// states one: AddGrant always stores one, the empty Kind for a request with none, so a row it writes is stored, and a
// row stored before kinds were kept reads back unstored with the empty Kind. Expectation is the expectation the grant
// was granted with, as the JSON its caller wrote, and the empty string when the row states none.
type GrantRow struct {
	ID           string
	Project      string
	Holder       string
	Host         string
	ClientHost   string
	ClientPlaced bool
	ClientPID    int
	ClientStart  int64
	Pools        string
	Command      []string
	Members      []GrantMember
	Granted      time.Time
	Kind         string
	KindStored   bool
	Expectation  string
}

// AddGrant stores row and its members in one write transaction. It returns an error matching ErrMemberGranted,
// and writes nothing, when a live grant already holds one of the members. The write lock that the transaction takes
// up front keeps the check and the insert atomic against other writers.
func (s *Store) AddGrant(ctx context.Context, row GrantRow) error {
	return s.addGrant(ctx, row, nil)
}

// CommandWriter pins the active implementation turn that requested local work.
// A writer works directly in Workspace. Worktree is the detached reader checkout.
type CommandWriter struct {
	Step, Host, Workspace, Epic, Task, Agent string
	Round                                    int
	Seq                                      int64
	Since                                    time.Time
}

// CommandWriter returns zero outside a live writing turn.
func (r StepRow) CommandWriter() CommandWriter {
	if r.Role != "implementer" || r.ReadOnly || r.Scratch || r.End != "" || r.LoopHeld || r.LoopLimited ||
		r.LoopStage != StepStageTurn || r.Epic == "" || r.Task == "" || r.Host == "" || r.Workspace == "" || r.Agent == "" {
		return CommandWriter{}
	}
	return CommandWriter{Step: r.ID, Host: r.Host, Workspace: r.Workspace, Epic: r.Epic, Task: r.Task, Agent: r.Agent,
		Round: r.LoopRound, Seq: r.LoopSeq, Since: r.LoopStageFrom}
}

// SameTurn compares the persisted turn identity at the step clock's whole-second precision.
func (w CommandWriter) SameTurn(other CommandWriter) bool {
	if w.Since.Unix() != other.Since.Unix() {
		return false
	}
	w.Since = other.Since
	return w == other
}

// ErrWriterChanged means that the writer or the bounded ruling expired before admission.
var ErrWriterChanged = errors.New("command writer or ruling no longer current")

// WriterAdmission ties the next grant to the immediately preceding member
// of the same decision. The first request has no predecessor.
type WriterAdmission struct {
	Writer            CommandWriter
	Request, Previous string
	Expires           time.Time
}

func (a WriterAdmission) follows(runs []sqlcgen.WriterCommandsRow) bool {
	if len(runs) == 0 || fmt.Sprintf("c%d", runs[0].ID) != a.Request || runs[0].State != CommandQueued {
		return false
	}
	if len(runs) == 1 {
		return a.Previous == ""
	}
	prior := runs[1]
	return prior.State == CommandEnded && (a.Previous == "" || (fmt.Sprintf("c%d", prior.ID) == a.Previous &&
		prior.ID < runs[0].ID && prior.EndState == "exited" && prior.Machine == a.Writer.Host))
}

// AddWriterGrant checks the live turn and expiry under the same writer lock as
// the grant. A hold, end or new turn during admission cannot inherit permission.
func (s *Store) AddWriterGrant(ctx context.Context, row GrantRow, a WriterAdmission, now func() time.Time) error {
	return s.addGrant(ctx, row, func(q *sqlcgen.Queries) error {
		writer := a.Writer
		step, err := requireStep(ctx, q, writer.Step)
		if err != nil {
			return err
		}
		current, err := toStepRow(step)
		if err != nil {
			return err
		}
		if writer.Step == "" || !current.CommandWriter().SameTurn(writer) {
			return ErrWriterChanged
		}
		// Open commands sort first, then ended commands newest first. Never
		// inherit permission past another open command, stop, loss or timeout.
		const currentAndPrevious = 2
		runs, err := q.WriterCommands(
			ctx,
			sqlcgen.WriterCommandsParams{Session: writer.Step, MaxRows: currentAndPrevious},
		)
		if err != nil {
			return fmt.Errorf("read writer command sequence: %w", err)
		}
		if !now().Before(a.Expires) || !a.follows(runs) {
			return ErrWriterChanged
		}
		return nil
	})
}

func (s *Store) addGrant(ctx context.Context, row GrantRow, check func(*sqlcgen.Queries) error) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if check != nil {
			if err := check(queries); err != nil {
				return err
			}
		}
		if err := bumpFleet(ctx, queries); err != nil {
			return err
		}
		return addGrantTx(ctx, queries, row)
	})
}

func addGrantTx(ctx context.Context, queries *sqlcgen.Queries, row GrantRow) error {
	command := row.Command
	if command == nil {
		command = []string{}
	}
	encoded, encodeErr := json.Marshal(command)
	if encodeErr != nil {
		return fmt.Errorf("encode command of grant %s: %w", row.ID, encodeErr)
	}
	if err := queries.InsertGrant(ctx, sqlcgen.InsertGrantParams{
		ID: row.ID, Project: row.Project, ClientPid: int64(row.ClientPID), ClientStart: row.ClientStart,
		Pools: row.Pools, Command: string(encoded), Granted: row.Granted.Unix(), Holder: row.Holder, Host: row.Host,
		ClientHost:  sql.NullString{String: row.ClientHost, Valid: true},
		Kind:        sql.NullString{String: row.Kind, Valid: true},
		Expectation: sql.NullString{String: row.Expectation, Valid: true},
	}); err != nil {
		return fmt.Errorf("insert grant %s: %w", row.ID, err)
	}
	for i, member := range row.Members {
		held, err := queries.CountMemberGrants(ctx, sqlcgen.CountMemberGrantsParams{
			Host: member.Host, Member: member.Member,
		})
		if err != nil {
			return fmt.Errorf("count grants of member %s of host %q: %w", member.Member, member.Host, err)
		}
		if held > 0 {
			return fmt.Errorf("member %s of host %q: %w", member.Member, member.Host, ErrMemberGranted)
		}
		if err = queries.InsertGrantMember(ctx, sqlcgen.InsertGrantMemberParams{
			Host: member.Host, Member: member.Member, GrantID: row.ID, Pool: member.Pool, Position: int64(i),
		}); err != nil {
			return fmt.Errorf("insert member %s of grant %s: %w", member.Member, row.ID, err)
		}
	}
	return nil
}

// EndGrant removes the grant with id and its members, so its members are free to grant again. An unknown id is not
// an error.
func (s *Store) EndGrant(ctx context.Context, id string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := bumpFleet(ctx, queries); err != nil {
			return err
		}
		return endGrantTx(ctx, queries, id)
	})
}

func endGrantTx(ctx context.Context, queries *sqlcgen.Queries, id string) error {
	if err := queries.DeleteGrantMembers(ctx, id); err != nil {
		return fmt.Errorf("delete members of grant %s: %w", id, err)
	}
	if err := queries.DeleteGrant(ctx, id); err != nil {
		return fmt.Errorf("delete grant %s: %w", id, err)
	}
	return nil
}

// Grants returns every live grant ordered by grant time then id, each with its members in the order AddGrant
// stored them. The grants and their members are read in one read transaction, so they come from one snapshot.
func (s *Store) Grants(ctx context.Context) ([]GrantRow, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin grants read: %w", err)
	}
	queries := sqlcgen.New(tx)
	rows, err := grantsTx(ctx, queries)
	if err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end grants read: %w", err)
	}
	return rows, nil
}

func grantsTx(ctx context.Context, queries *sqlcgen.Queries) ([]GrantRow, error) {
	grants, err := queries.ListGrants(ctx)
	if err != nil {
		return nil, fmt.Errorf("list grants: %w", err)
	}
	members, err := queries.ListGrantMembers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list grant members: %w", err)
	}
	byGrant := make(map[string][]GrantMember)
	for _, member := range members {
		byGrant[member.GrantID] = append(byGrant[member.GrantID], GrantMember{
			Host: member.Host, Pool: member.Pool, Member: member.Member,
		})
	}
	out := make([]GrantRow, 0, len(grants))
	for _, grant := range grants {
		var command []string
		if decodeErr := json.Unmarshal([]byte(grant.Command), &command); decodeErr != nil {
			return nil, fmt.Errorf("decode command of grant %s: %w", grant.ID, decodeErr)
		}
		out = append(out, GrantRow{
			ID:           grant.ID,
			Project:      grant.Project,
			Holder:       grant.Holder,
			Host:         grant.Host,
			ClientHost:   grant.ClientHost.String,
			ClientPlaced: grant.ClientHost.Valid,
			ClientPID:    int(grant.ClientPid),
			ClientStart:  grant.ClientStart,
			Pools:        grant.Pools,
			Command:      command,
			Members:      byGrant[grant.ID],
			Granted:      time.Unix(grant.Granted, 0),
			Kind:         grant.Kind.String,
			KindStored:   grant.Kind.Valid,
			Expectation:  grant.Expectation.String,
		})
	}
	return out, nil
}
