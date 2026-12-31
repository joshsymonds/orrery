package fleet

// Controller host IDs cannot contain NUL. A separate namespace lets
// pooled spending survive the last instance without changing old accounts.
func (h Host) account() string {
	if h.Pool != "" {
		return "\x00type/" + h.Pool
	}
	return h.ID
}

func (r *holding) account() string { return Host{ID: r.Host, Pool: r.Pool}.account() }

func (s *state) chargeHost(r *holding, cost int64) {
	if limit, ok := s.ProjectLimits[r.Request.Project]; ok {
		limit.Spent = addCost(limit.Spent, cost)
		s.ProjectLimits[r.Request.Project] = limit
	}
	key := r.account()
	s.Spent[key] = addCost(s.Spent[key], cost)
}

// Each fork copies its lanes. Mirror the remaining pool balance within
// that fork while exploring an offer, rolling back or forecasting.
func (pl *planner) adjustAccount(ln *lane, delta int64) {
	ln.left += delta
	if ln.m.Host.Pool == "" || delta == 0 {
		return
	}
	for _, other := range pl.lanes {
		if other != ln && other.m.Host.Pool == ln.m.Host.Pool {
			other.left += delta
		}
	}
}
