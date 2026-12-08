package route

import "errors"

// ErrNoHistory is what the notice history answers with while no store is attached: the Notices service's List and
// ReadAll return it when their history is nil, as enginehost's PageNotices does.
var ErrNoHistory = errors.New("no notice history store attached")
