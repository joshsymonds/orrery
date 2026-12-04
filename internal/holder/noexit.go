package holder

import (
	"errors"
	"fmt"
)

// ErrNoExitRecord means a holder ended and no exit record can be read for it: the holder wrote none, or the host it ran
// on stopped answering before a controller could read one. A NoExitRecordError is Is of it.
var ErrNoExitRecord = errors.New("holder: no exit record")

// NoExitRecordError reports a holder that ended with no exit record a controller can read. Where names the place the
// record was looked for. Host names the host the holder ran on, and is empty when it ran on this machine.
type NoExitRecordError struct {
	Host  string
	Where string
}

// Error names Host when it is set, and otherwise the place Where the record was looked for.
func (e NoExitRecordError) Error() string {
	if e.Host != "" {
		return fmt.Sprintf("holder: no exit record on %s", e.Host)
	}
	return fmt.Sprintf("holder: no exit record exit in %s", e.Where)
}

// Is reports whether target is ErrNoExitRecord, so errors.Is finds it through a NoExitRecordError.
func (e NoExitRecordError) Is(target error) bool {
	return target == ErrNoExitRecord
}
