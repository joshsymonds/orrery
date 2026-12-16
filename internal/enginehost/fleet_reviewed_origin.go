package enginehost

// reviewedOrigins is the trusted origin source of a managed projectExchange check. It is the origin function of the
// composition's own work authority, the one the ruled ingress binds with, so the producer and the authority resolve every
// origin through the same installation policy. A pool without a ruled ingress, or an ingress whose binder is not that
// authority, has no managed origin, and nil refuses managed checks. Ordinary work never reads it.
func reviewedOrigins(captures *Captures) FleetOrigins {
	if captures == nil {
		return nil
	}
	ingress := ingressOf(captures.captures.pools)
	if ingress == nil {
		return nil
	}
	work, ok := ingress.Binder.(*workAuthority)
	if !ok || work == nil {
		return nil
	}
	return work.origins
}
