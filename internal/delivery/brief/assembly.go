package brief

import v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"

func (p *page) assembly(v view, ids []string) {
	if len(ids) == 0 {
		return
	}
	p.line("Assembly", "Inspect each revision as it arrives and integrate usable work. "+
		"Ask the Director to route interaction Findings by ID while you continue.")
	inputs := make([]string, 0, len(ids))
	for _, id := range ids {
		ch := v.change(id)
		if ch == nil || ch.Generation != v.i.Generation {
			inputs = append(inputs, facts(id, "no current Change"))
			continue
		}
		inputs = append(inputs, facts(id, ch.Phase, at("retained ", ch.Revision)))
	}
	p.list("Integrate Change", inputs)
}

// Some handoffs cite a durable subject instead of a returning execution.
func (p *page) assemblyNotice(d *v1.Design, n *v1.Notice) bool {
	switch n.Cause {
	case "submitted contribution":
		k := (view{d: d}).candidate(n.Source)
		p.line("Change", k.GetAssembler())
		p.line("Candidate revision", k.GetRevision())
		return true
	case "correction":
		for _, f := range d.Findings {
			if f.Id == n.Source {
				p.line(
					"Finding",
					facts(named(f.GetEvidence().GetSubject()), clip(f.GetEvidence().GetText(), maxExtract)),
				)
				return true
			}
		}
	}
	return false
}
