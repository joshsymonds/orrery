package enginehost

import "context"

// reviewedSelector is the selector the gate of a resolved physical check carries to Resolve. Only a projectExchange check
// has one: its selector is derived from the check, so Resolve must reopen and match it before any placement. Any other check
// carries none and stays ordinary work.
// The bool reports whether the check is a projectExchange check and so carries the selector.
func (check *physicalCheck) reviewedSelector(ctx context.Context) (ReviewedSelector, bool, error) {
	if check.spec.exchange == nil {
		return ReviewedSelector{}, false, nil
	}
	sel, err := check.producer.selection(ctx, check)
	if err != nil {
		return ReviewedSelector{}, false, err
	}
	return sel, true, nil
}
