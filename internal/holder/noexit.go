package holder

import (
	"errors"
	"fmt"
)

// ErrNoExitRecord means a holder ended and no exit record can be read for it: the holder wrote none, or the host it ran
// on stopped answering before a controller could read one. A NoExitRecordError is Is of it.
var ErrNoExitRecord = errors.New("holder: no exit record")

// NoExitRecordError reports a holder that ended with no exit record a controller can read. Where names the place the
// record was looked for. Host names the host the holder ran on, and is empty when it ran on this machine. HostGone
// reports that the host stopped answering while the controller waited, so a record may exist there that cannot be
// read now.
type NoExitRecordError struct {
	Host     string
	HostGone bool
	Where    string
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

// HostLeaver is an optional interface a Link may implement to report whether its host stopped answering while a
// Process waited for the holder's end. It returns the host's name and whether the host has stopped answering.
type HostLeaver interface {
	HostLeft() (host string, left bool)
}
