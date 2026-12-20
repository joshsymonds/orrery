package main

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/stepmcp"
)

func TestBlueprintImageText(t *testing.T) {
	t.Parallel()
	result := stepmcp.ToolResult{
		Content: []stepmcp.Content{{Type: "image", MIMEType: "image/png", Data: []byte("abc")}},
	}
	if got := epicText(result); got != "data:image/png;base64,YWJj" {
		t.Fatalf("missing image in tool response: %q", got)
	}
}
