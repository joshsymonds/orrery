package store

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// HoldRow is an owner hold on a pool member of a host. Host is the host whose pool the member belongs to: the pools of
// two hosts are two pools, so a hold on a member of one host leaves the member of that name on another host alone. A
// hold stored before holds named a host has the Host "" until NameUnhostedHolds names it. Since is stored at
// whole-second precision.
type HoldRow struct {
	Host   string
	Member string
	Since  time.Time
}

// AddHold stores a hold on row.Member of row.Host. A member already held on that host keeps its stored row, so the
// first hold's since stands and no error is returned.
func (s *Store) AddHold(ctx context.Context, row HoldRow) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if advanceErr := bumpFleet(ctx, queries); advanceErr != nil {
			return advanceErr
		}
		if err := queries.InsertHold(ctx, sqlcgen.InsertHoldParams{
			Host: row.Host, Member: row.Member, Since: row.Since.Unix(),
		}); err != nil {
			return fmt.Errorf("insert hold on member %s of host %q: %w", row.Member, row.Host, err)
		}
		return nil
	})
}

// EndHold removes the hold on member of host, so the member is free again. A member that is not held is not an error.
func (s *Store) EndHold(ctx context.Context, host, member string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if advanceErr := bumpFleet(ctx, queries); advanceErr != nil {
			return advanceErr
		}
		if err := queries.DeleteHold(ctx, sqlcgen.DeleteHoldParams{Host: host, Member: member}); err != nil {
			return fmt.Errorf("delete hold on member %s of host %q: %w", member, host, err)
		}
		return nil
	})
}

// Holds returns every hold ordered by member, then host.
func (s *Store) Holds(ctx context.Context) ([]HoldRow, error) {
	return holdsTx(ctx, sqlcgen.New(s.read))
}

func holdsTx(ctx context.Context, queries *sqlcgen.Queries) ([]HoldRow, error) {
	holds, err := queries.ListHolds(ctx)
	if err != nil {
		return nil, fmt.Errorf("list holds: %w", err)
	}
	out := make([]HoldRow, 0, len(holds))
	for _, hold := range holds {
		out = append(out, HoldRow{Host: hold.Host, Member: hold.Member, Since: time.Unix(hold.Since, 0)})
	}
	return out, nil
}

// NameUnhostedHolds names each hold whose host is "", one stored before holds named a host, which held its member in
// every host's pool: it stores a hold on that member for each of hosts, with the unhosted hold's since unless the host
// already holds the member, and removes the unhosted hold, in one write. A host given as "" is skipped, and with no
// other host given it changes nothing, so the unhosted holds stay. It returns how many unhosted holds it named.
func (s *Store) NameUnhostedHolds(ctx context.Context, hosts []string) (int, error) {
	to := slices.DeleteFunc(slices.Clone(hosts), func(host string) bool { return host == "" })
	if len(to) == 0 {
		return 0, nil
	}
	named := 0
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		named = 0
		unhosted, err := queries.ListUnhostedHolds(ctx)
		if err != nil {
			return fmt.Errorf("list unhosted holds: %w", err)
		}
		if len(unhosted) == 0 {
			return nil
		}
		if advanceErr := bumpFleet(ctx, queries); advanceErr != nil {
			return advanceErr
		}
		for _, hold := range unhosted {
			for _, host := range to {
				if err = queries.InsertHold(ctx, sqlcgen.InsertHoldParams{
					Host: host, Member: hold.Member, Since: hold.Since,
				}); err != nil {
					return fmt.Errorf("name hold on member %s for host %q: %w", hold.Member, host, err)
				}
			}
		}
		if err = queries.DeleteUnhostedHolds(ctx); err != nil {
			return fmt.Errorf("delete unhosted holds: %w", err)
		}
		named = len(unhosted)
		return nil
	})
	return named, err
}
