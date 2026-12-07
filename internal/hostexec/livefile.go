package hostexec

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/joshsymonds/orrery/internal/holder"
)

// ReadLive reads the live output a running gate's holder publishes in dir on host, from the file holder.LiveFileName
// there, and parses it. A missing file is returned wrapping the ReadFile error, which matches fs.ErrNotExist, and a file
// that does not parse is returned wrapping the parse error.
func ReadLive(ctx context.Context, host Host, dir string) (holder.LiveOutput, error) {
	data, err := host.ReadFile(ctx, filepath.Join(dir, holder.LiveFileName))
	if err != nil {
		return holder.LiveOutput{}, fmt.Errorf("hostexec: read live output in %s: %w", dir, err)
	}
	live, err := holder.ParseLive(data)
	if err != nil {
		return holder.LiveOutput{}, fmt.Errorf("hostexec: live output in %s: %w", dir, err)
	}
	return live, nil
}
