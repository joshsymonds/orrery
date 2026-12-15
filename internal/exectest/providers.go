package exectest

import (
	"fmt"
	"os"
	"path/filepath"
)

// ProviderGuard records unexpected provider launches for a TestMain.
type ProviderGuard struct {
	log string
}

// IsolateProviders gives the suite private role and provider settings before any parallel tests start.
// A fixture can still name its fake explicitly or put it first on PATH. A bare lookup otherwise reaches
// a guard that records only the executable name, since arguments can contain prompts and credentials.
func IsolateProviders(dir string) (ProviderGuard, error) {
	const privateMode = 0o700
	for _, key := range []string{
		"OPENAI_API_KEY", "CODEX_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
	} {
		if err := os.Unsetenv(key); err != nil {
			return ProviderGuard{}, fmt.Errorf("unset %s: %w", key, err)
		}
	}
	for _, key := range []string{"XDG_CONFIG_HOME", "CODEX_HOME", "CLAUDE_CONFIG_DIR"} {
		home := filepath.Join(dir, key)
		if err := os.Mkdir(home, privateMode); err != nil {
			return ProviderGuard{}, fmt.Errorf("make %s: %w", key, err)
		}
		if err := os.Setenv(key, home); err != nil {
			return ProviderGuard{}, fmt.Errorf("set %s: %w", key, err)
		}
	}
	guard := filepath.Join(dir, "guard")
	if err := os.Mkdir(guard, privateMode); err != nil {
		return ProviderGuard{}, fmt.Errorf("make provider guard directory: %w", err)
	}
	const script = `#!/bin/sh
name=${0##*/}
printf '%s\n' "$name" >> "${0%/*}/calls"
echo "unexpected $name launch, configure a fake provider" >&2
exit 97
`
	for _, name := range []string{"claude", "codex"} {
		if err := Write(filepath.Join(guard, name), []byte(script), privateMode); err != nil {
			return ProviderGuard{}, err
		}
	}
	if err := os.Setenv("PATH", guard+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		return ProviderGuard{}, fmt.Errorf("set PATH: %w", err)
	}
	return ProviderGuard{log: filepath.Join(guard, "calls")}, nil
}

// Check fails the suite even if a test ignored a provider's exit status.
func (g ProviderGuard) Check(code int) int {
	calls, err := os.ReadFile(g.log)
	switch {
	case os.IsNotExist(err):
		return code
	case err != nil:
		fmt.Fprintf(os.Stderr, "read provider guard log: %v\n", err)
	default:
		fmt.Fprintf(os.Stderr, "unexpected provider launches via PATH:\n%s", calls)
	}
	return 1
}
