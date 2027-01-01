package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestEvalDispatch(t *testing.T) {
	var out, stderr bytes.Buffer
	code := run([]string{"eval", "plan"}, nil, &out, &stderr, func(string) string { return "" })
	if code == 0 || !strings.Contains(stderr.String(), "--config") {
		t.Fatalf("eval plan without config: %d %s %s", code, out.String(), stderr.String())
	}
}
