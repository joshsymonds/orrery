package store

import "context"

// ShippingInstructions is supplied by the owner controls workstream.
func (*Store) ShippingInstructions(context.Context, string) (string, error) { return "", nil }
