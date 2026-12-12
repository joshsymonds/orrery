package enginehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
)

// reportedPulseEnvScript writes the names of the run-info and pulse files the gate's environment gives, one to a
// line, to the file $RECORD names, then exits 0.
const reportedPulseEnvScript = `printf '%s\n%s\n' "$ORRERY_RUN_INFO" "$ORRERY_RUN_PULSE" > "$RECORD"; exit 0`

// TestReportedPulseEnvNamesHolderFile checks that a gate's environment names the pulse file in its holder's directory,
// beside its run-info file, and that a pulse file the gate's orreryd inherited is not what the gate runs with.
func TestReportedPulseEnvNamesHolderFile(t *testing.T) {
	t.Parallel()
	record := filepath.Join(t.TempDir(), "env")
	run := costLedgerHeldGate(t, gateTestHost())
	run.Argv = []string{"/bin/sh", "-c", reportedPulseEnvScript}
	run.Environ = gateEnv("RECORD="+record, "ORRERY_RUN_PULSE=/inherited/pulse")
	req := costLedgerRequest(grants.KindCapture, run.Argv)
	if _, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run); err != nil {
		t.Fatalf("runGrantedGate: %v", err)
	}
	data, err := os.ReadFile(filepath.Clean(record))
	if err != nil {
		t.Fatalf("read the gate's environment record: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("the gate's environment record = %q, want the run-info and pulse file names", data)
	}
	infoPath, pulsePath := lines[0], lines[1]
	if want := filepath.Join(filepath.Dir(infoPath), holder.PulseFileName); pulsePath != want {
		t.Fatalf("ORRERY_RUN_PULSE = %q, want %q: the pulse file in the holder directory the run-info file is in",
			pulsePath, want)
	}
}
