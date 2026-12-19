package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/lib/pq"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ShippingLanding describes the last known landing on a checkout. Neither
// landing nor a version tag establishes what a host is running.
type ShippingLanding struct {
	Repository, ID, Tag string
	At                  int64
}

// ShippingContext reads the latest landing and host observations only when
// a new judgment is necessary. Heartbeats do not invalidate a selection.
func (s *Store) ShippingContext(ctx context.Context, repos []string) ([]ShippingLanding, []HostReport, error) {
	var landings []ShippingLanding
	var reports []HostReport
	err := readEngineDBTx(ctx, s.read, func(db sqlcgen.DBTX) (err error) {
		hosts, err := sqlcgen.New(db).ListHostReports(ctx)
		if err != nil {
			return fmt.Errorf("read fleet observations: %w", err)
		}
		for _, host := range hosts {
			reports = append(reports, hostReportOf(host))
		}
		rows, err := db.QueryContext(ctx, `SELECT repository,id,release_tag,landing
 FROM epics WHERE repository=ANY($1::text[]) AND landing>0
 AND (repository,landing) IN (SELECT repository,max(landing) FROM epics
 WHERE repository=ANY($1::text[]) GROUP BY repository) ORDER BY repository,id`, pq.Array(repos))
		if err != nil {
			return fmt.Errorf("read recent landings: %w", err)
		}
		defer func() { err = errors.Join(err, rows.Close()) }()
		for rows.Next() {
			var l ShippingLanding
			if err = rows.Scan(&l.Repository, &l.ID, &l.Tag, &l.At); err != nil {
				return fmt.Errorf("read landing: %w", err)
			}
			landings = append(landings, l)
		}
		return rows.Err()
	})
	return landings, reports, err
}
