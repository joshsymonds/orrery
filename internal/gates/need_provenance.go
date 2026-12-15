package gates

// NeedProvenance describes the whole resolved list. Only a resolver that
// observed omission can mark it implicit. Empty (including legacy rows)
// and unrecognized values leave every member binding.
type NeedProvenance string

// ImplicitDefault marks the compatibility member supplied for omitted needs.
const ImplicitDefault NeedProvenance = "implicit_default"

func needProvenance(omitted bool) NeedProvenance {
	if omitted {
		return ImplicitDefault
	}
	return ""
}

// ManagedNeeds projects a resolved list for managed scheduling without
// changing the original holds. A marker on any other shape is ambiguous.
func ManagedNeeds(needs []Need, provenance NeedProvenance) []Need {
	if provenance == ImplicitDefault && len(needs) == 1 && needs[0] == (Need{Pool: DefaultPool, Count: 1}) {
		return nil
	}
	return needs
}
