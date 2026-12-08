package store

import "context"

// Call is one store call a CallObserver is told of: a write transaction, or a call on the read pool. Write is set for a
// write. Queries are the sqlc names of the statements the call ran, in order, as statementName gives them.
type Call struct {
	Write   bool
	Queries []string
}

// CallObserver is told of the store's calls, so a test can count, hold and fail them (see WithCallObserver).
//
// Read is called once for each call on the read pool, once the call ends, with the call's queries; a read transaction
// is one call. Statement is called on the writer before each statement of a write transaction, with the statement's
// name, and a non-nil error fails that statement: the write rolls back and returns the error, wrapped. Commit is called
// once for each write transaction, after its statements and epic flushes ran and before COMMIT, on the writing
// goroutine while the write lock is held. A Commit that blocks holds the write open, and a non-nil error rolls the write
// back and is returned, wrapped. Migrations and the fresh schema are not reported.
type CallObserver interface {
	Read(Call)
	Statement(ctx context.Context, query string) error
	Commit(ctx context.Context, call Call) error
}
