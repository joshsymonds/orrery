package holder

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// LiveFileName is the file a holder writes a running gate child's output to, in its directory, while the child runs.
const LiveFileName = "live.json"

// liveEvery is how often, on the holder's clock, a holder writes a running gate child's output to LiveFileName.
const liveEvery = time.Second

// liveTailBytes is the newest bytes of each of the child's streams a live write carries.
const liveTailBytes = 8 << 10

// LiveOutput is a running gate child's output as its holder publishes it in LiveFileName: the newest bytes of its stdout
// and of its stderr, the total bytes each stream has carried so far, the key lines of both so far, and the time of the
// write on the holder's clock.
type LiveOutput struct {
	Stdout      string    `json:"stdout"`
	StdoutBytes int64     `json:"stdoutBytes"`
	Stderr      string    `json:"stderr"`
	StderrBytes int64     `json:"stderrBytes"`
	KeyLines    []string  `json:"keyLines"`
	At          time.Time `json:"at"`
}

// ParseLive decodes the JSON form of a LiveOutput, as LiveFileName holds it.
func ParseLive(data []byte) (LiveOutput, error) {
	var live LiveOutput
	if err := json.Unmarshal(data, &live); err != nil {
		return LiveOutput{}, fmt.Errorf("holder: parse %s: %w", LiveFileName, err)
	}
	return live, nil
}

// writeLive replaces LiveFileName in dir with live. It writes the JSON form to a temporary file in dir and renames that
// over LiveFileName, so a reader sees either the previous file or the new one, never a partial one. The temporary file
// is removed when the write fails.
func writeLive(dir string, live LiveOutput) error {
	data, err := json.Marshal(live)
	if err != nil {
		return fmt.Errorf("holder: encode %s: %w", LiveFileName, err)
	}
	tmp, err := os.CreateTemp(dir, LiveFileName+".tmp-*")
	if err != nil {
		return fmt.Errorf("holder: create temporary %s: %w", LiveFileName, err)
	}
	tmpPath := tmp.Name()
	err = writeAndClose(tmp, data)
	if err == nil {
		err = os.Rename(tmpPath, filepath.Join(dir, LiveFileName))
	}
	if err != nil {
		if rmErr := os.Remove(tmpPath); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			err = errors.Join(err, rmErr)
		}
		return fmt.Errorf("holder: write %s: %w", LiveFileName, err)
	}
	return nil
}

// writeAndClose writes data to f and closes it, and joins the errors of both.
func writeAndClose(f *os.File, data []byte) error {
	_, err := f.Write(data)
	return errors.Join(err, f.Close())
}
