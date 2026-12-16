package enginehost

import "context"

// reviewedSelector is the selector the gate of a resolved physical check carries to Resolve. Only a projectExchange check
// has one: its selector is derived from the check, so Resolve must reopen and match it before any placement. Any other check
// carries none and stays ordinary work.
func (check *physicalCheck) reviewedSelector(ctx context.Context) (*ReviewedSelector, error) {
	if check.spec.exchange == nil {
		return nil, nil
	}
	sel, err := check.producer.selection(ctx, check)
	if err != nil {
		return nil, err
	}
	return &sel, nil
}
