package calibration

type comparison struct {
	Criterion, Version, ModelA, ModelB string
	Calibration, Holdout               overlap
	MatchedA, MatchedB                 summary
	DisagreementIDs                    []string
}

type overlap struct {
	Shared       int
	OnlyA, OnlyB []string
}

func compare(a, b group, pa, pb partition) comparison {
	c := comparison{Criterion: a.Criterion, Version: a.Version, ModelA: a.Model, ModelB: b.Model}
	c.Calibration = match(pa.calibration, pb.calibration, nil)
	var left, right []Row
	c.Holdout = match(pa.holdout, pb.holdout, func(x, y Row) {
		left = append(left, x)
		right = append(right, y)
		if decide(x, a.Thresholds) != decide(y, b.Thresholds) {
			c.DisagreementIDs = append(c.DisagreementIDs, x.ID)
		}
	})
	c.MatchedA = summarize(left, a.Thresholds)
	c.MatchedB = summarize(right, b.Thresholds)
	return c
}

// Inputs are sorted by ID. A missing probability is still a paired observation.
func match(a, b []Row, paired func(Row, Row)) overlap {
	var o overlap
	for len(a) > 0 || len(b) > 0 {
		switch {
		case len(b) == 0 || len(a) > 0 && a[0].ID < b[0].ID:
			o.OnlyA = append(o.OnlyA, a[0].ID)
			a = a[1:]
		case len(a) == 0 || b[0].ID < a[0].ID:
			o.OnlyB = append(o.OnlyB, b[0].ID)
			b = b[1:]
		default:
			o.Shared++
			if paired != nil {
				paired(a[0], b[0])
			}
			a, b = a[1:], b[1:]
		}
	}
	return o
}
