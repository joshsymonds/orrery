package acceptance

import (
	"context"
	"time"
)

func (l *Ledger) Inspect(context.Context, Inputs, Ref) (Report, error) { return Report{}, nil }
func (l *Ledger) Request(context.Context, Inputs, Ref, string, time.Time) (Receipt, error) {
	return Receipt{}, nil
}
func (l *Ledger) Settle(context.Context, Inputs, string, time.Time) (Settlement, error) {
	return Settlement{}, nil
}
func (l *Ledger) Retry(context.Context, Inputs, Ref, string, string, time.Time) (Work, error) {
	return Work{}, nil
}
func (l *Ledger) Equate(context.Context, Inputs, Equivalence) error { return nil }
func (l *Ledger) Assemble(context.Context, Inputs, Plan, time.Time) (Assembly, error) {
	return Assembly{}, nil
}
func (l *Ledger) Authorize(context.Context, Inputs, Ref, string, string) (Report, error) {
	return Report{}, nil
}
func (l *Ledger) Advise(context.Context, Inputs, Ref, string, time.Time) (string, error) {
	return "", nil
}
func (l *Ledger) Command(Inputs, Work) (string, error) { return "", nil }
