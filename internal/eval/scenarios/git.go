package scenarios

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Import just the supplied blobs. A distinct commit per packet keeps even
// byte-identical trees separate in pool.Group. snapshot.Prepare copies only
// the selected tree, stripping the source commit and history.
func commits(ctx context.Context, repo string, items []scenario) ([]string, error) {
	if err := os.Mkdir(repo, 0700); err != nil {
		return nil, fmt.Errorf("create fixture repository: %w", err)
	}
	if _, err := git(
		ctx,
		repo,
		nil,
		"init",
		"--bare",
		"--template=",
		"--object-format=sha1",
		"-b",
		"main",
	); err != nil {
		return nil, err
	}
	var stream bytes.Buffer
	file := func(name, body string) {
		fmt.Fprintf(&stream, "M 100644 inline %s\ndata %d\n%s\n", name, len(body), body)
	}
	for i, s := range items {
		fmt.Fprintf(&stream, "commit refs/heads/main\nmark :%d\n", i+1)
		stream.WriteString("committer Example <example@example.test> 1700000000 +0000\n")
		fmt.Fprintf(&stream, "data %d\n%s\ndeleteall\n", len(s.id), s.id)
		file("go.mod", "module example.test/sample\n\ngo 1.24\n")
		file("app/app.go", s.source)
		if s.tests != "" {
			file("app/app_test.go", s.tests)
		}
		fmt.Fprintf(&stream, "\nget-mark :%d\n", i+1)
	}
	stream.WriteString("done\n")
	out, err := git(ctx, repo, &stream, "fast-import", "--quiet", "--done")
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(out)
	if len(ids) != len(items) {
		return nil, fmt.Errorf("git returned %d revisions for %d scenarios", len(ids), len(items))
	}
	return ids, nil
}

func git(ctx context.Context, repo string, input *bytes.Buffer, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	// #nosec G204 -- fixed local Git operations on a new directory and synthetic source.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = repo
	cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ALLOW_PROTOCOL="}
	if input != nil {
		cmd.Stdin = input
	}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("scenario git %s: %w", args[0], err)
	}
	return string(out), nil
}
