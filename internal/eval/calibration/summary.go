package calibration

import "github.com/joshsymonds/vada/internal/eval/score"

type side struct {
	evidence
	ErrorRate *float64
	WrongIDs  []string
}

type unknown struct {
	YesIDs, NoIDs []string
	Abstained     int
}

type summary struct {
	Rows, Clusters            int
	ActualYes, ActualNo       int
	Yes, No                   side
	AbstainedYes, AbstainedNo int
	Coverage                  *float64
	Unknown                   unknown
	MissingProbabilityIDs     []string
	KnownUSD                  *float64
	MissingUSD                int
}

const (
	accept  = "yes"
	reject  = "no"
	abstain = "abstain"
)

func decide(r Row, t *score.Thresholds) string {
	switch {
	case r.Probability == nil || t == nil:
		return abstain
	case *r.Probability >= t.Accept:
		return accept
	case *r.Probability <= t.Reject:
		return reject
	default:
		return abstain
	}
}

func fraction(n, d int) *float64 {
	if d == 0 {
		return nil
	}
	return new(float64(n) / float64(d))
}

func summarize(rows []Row, t *score.Thresholds) summary {
	s := summary{Rows: len(rows)}
	clusters := make(map[string]bool)
	yes, no := make(map[string]bool), make(map[string]bool)
	for _, r := range rows {
		clusters[r.Cluster] = true
		s.recordCost(r)
		if r.Probability == nil {
			s.MissingProbabilityIDs = append(s.MissingProbabilityIDs, r.ID)
		}
		answer := decide(r, t)
		if r.Label == nil {
			s.Unknown.record(r.ID, answer)
			continue
		}
		if *r.Label {
			s.ActualYes++
		} else {
			s.ActualNo++
		}
		switch answer {
		case accept:
			s.Yes.record(yes, r, true)
		case reject:
			s.No.record(no, r, false)
		default:
			if *r.Label {
				s.AbstainedYes++
			} else {
				s.AbstainedNo++
			}
		}
	}
	s.Clusters = len(clusters)
	s.Coverage = fraction(s.Yes.Decisions+s.No.Decisions, s.ActualYes+s.ActualNo)
	s.Yes.ErrorRate = fraction(s.Yes.Wrong, s.Yes.Decisions)
	s.No.ErrorRate = fraction(s.No.Wrong, s.No.Decisions)
	return s
}

func (s *summary) recordCost(r Row) {
	if r.USD == nil {
		s.MissingUSD++
		return
	}
	if s.KnownUSD == nil {
		s.KnownUSD = new(float64)
	}
	*s.KnownUSD += *r.USD
}

func (s *side) record(seen map[string]bool, r Row, yes bool) {
	s.add(seen, r, yes)
	if *r.Label != yes {
		s.WrongIDs = append(s.WrongIDs, r.ID)
	}
}

func (u *unknown) record(id, answer string) {
	switch answer {
	case accept:
		u.YesIDs = append(u.YesIDs, id)
	case reject:
		u.NoIDs = append(u.NoIDs, id)
	default:
		u.Abstained++
	}
}
