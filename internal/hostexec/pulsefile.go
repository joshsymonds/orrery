package hostexec

import (
	"path/filepath"

	"github.com/joshsymonds/orrery/internal/holder"
)

// PulseFilePath returns the file in the holder directory dir that a gate's runner writes its pulse samples to, the file
// the gate's environment names in runinfo.PulseEnv. An engine package takes the path from here, since the seam keeps the
// holder package out of its code.
func PulseFilePath(dir string) string {
	return filepath.Join(dir, holder.PulseFileName)
}
