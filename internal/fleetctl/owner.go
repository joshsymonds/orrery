package fleetctl

import "context"

// Owner names the epic_host_calls row a Work belongs to: the epic the row is for, and the row's seq. A drive that queues a
// Work under an Owner carries it in the context the Work is queued with, so that the Result that settles the Work can name
// the row it answers.
type Owner struct {
	Epic string
	Seq  int64
}

// ownerKey is the context key WithOwner stores an Owner under.
type ownerKey struct{}

// WithOwner returns a copy of ctx that carries owner, so that OwnerOf reads it back.
func WithOwner(ctx context.Context, owner Owner) context.Context {
	return context.WithValue(ctx, ownerKey{}, owner)
}

// OwnerOf returns the Owner that ctx carries, and whether ctx carries one.
func OwnerOf(ctx context.Context) (Owner, bool) {
	owner, ok := ctx.Value(ownerKey{}).(Owner)
	return owner, ok
}
