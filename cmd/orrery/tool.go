package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// toolsListed ends every usage error about a tool name, here and in the commands that give the tools of the table
// their own usage: it says where the tools are listed.
const toolsListed = "`orrery tool --help` lists the tools"

// toolUsagef returns a usage error with the formatted message, then toolsListed.
func toolUsagef(format string, args ...any) error {
	return usagef(format+"; "+toolsListed, args...)
}

// runTool implements `orrery tool`. With no argument it is a usage error. With --help alone it prints each tool's name
// and description, a tab between them, in the order tools/list gives them. With NAME it runs that tool, reading its
// arguments as one JSON object on stdin, where empty stdin is {}, and prints the result text on stdout. A tool error
// prints its text on stderr and exits 1. With NAME --help it prints the tool's description and its input schema.
func runTool(
	ctx context.Context, opts globals, args []string, stdin io.Reader, stdout, stderr io.Writer,
	getenv func(string) string,
) error {
	if len(args) == 0 {
		return toolUsagef("tool: no tool named")
	}
	table, err := newToolTable(opts, getenv)
	if err != nil {
		return fmt.Errorf("tool: %w", err)
	}
	switch {
	case len(args) == 1 && isHelpFlag(args[0]):
		listTools(table, stdout)
		return nil
	case len(args) > 2 || len(args) == 2 && !isHelpFlag(args[1]):
		return toolUsagef("tool %s: takes its arguments as one JSON object on stdin", args[0])
	}
	tool, ok := table.Lookup(args[0])
	if !ok {
		return toolUsagef("unknown tool %q", args[0])
	}
	if len(args) == 2 {
		return printToolHelp(tool, stdout)
	}
	return callTool(ctx, table, tool.Name, stdin, stdout, stderr)
}

// listTools prints each tool of table as its name, a tab and its description.
func listTools(table *stepmcp.Table, stdout io.Writer) {
	for _, tool := range table.Tools() {
		fmt.Fprintf(stdout, "%s\t%s\n", tool.Name, tool.Description)
	}
}

// printToolHelp prints tool's description, then its input schema as indented JSON.
func printToolHelp(tool stepmcp.Tool, stdout io.Writer) error {
	var schema bytes.Buffer
	if err := json.Indent(&schema, tool.InputSchema, "", "  "); err != nil {
		return fmt.Errorf("tool %s: input schema: %w", tool.Name, err)
	}
	fmt.Fprintf(stdout, "%s\n%s\n", tool.Description, schema.String())
	return nil
}

// callTool runs the tool named name of table with the JSON object on stdin, where empty stdin is {}. Its result text
// goes to stdout, or to stderr with exit 1 when the tool answers with an error. Stdin that is not a JSON object is a
// usage error.
func callTool(
	ctx context.Context, table *stepmcp.Table, name string, stdin io.Reader, stdout, stderr io.Writer,
) error {
	input, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("tool %s: read stdin: %w", name, err)
	}
	if len(bytes.TrimSpace(input)) == 0 {
		input = nil
	}
	result, err := table.Call(ctx, name, input)
	if errors.Is(err, stepmcp.ErrBadArguments) {
		return toolUsagef("tool %s: stdin is not a JSON object", name)
	}
	if err != nil {
		return fmt.Errorf("tool %s: %w", name, err)
	}
	if result.IsError {
		fmt.Fprintln(stderr, epicText(result))
		return statusError{code: exitFailure}
	}
	return printToolResult(stdout, result)
}

// Keep image bytes out of model text. Use a new private directory even
// when two immutable snapshots contain an image with the same name.
func printToolResult(stdout io.Writer, result stepmcp.ToolResult) error {
	for _, block := range result.Content {
		if block.Type != "image" {
			if _, err := fmt.Fprintln(stdout, block.Text); err != nil {
				return fmt.Errorf("print tool text: %w", err)
			}
			continue
		}
		if err := printImageFile(stdout, block); err != nil {
			return err
		}
	}
	return nil
}
func printImageFile(stdout io.Writer, block stepmcp.Content) error {
	dir, err := os.MkdirTemp("", "orrery-image-")
	if err != nil {
		return fmt.Errorf("create private image directory: %w", err)
	}
	ext := strings.TrimPrefix(block.MIMEType, "image/")
	if ext != "png" && ext != "jpeg" && ext != "gif" && ext != "webp" {
		return errors.Join(fmt.Errorf("unexpected image type %q", block.MIMEType), os.Remove(dir))
	}
	path := filepath.Join(dir, "capture."+ext)
	if err = writeReference(path, block.Data); err != nil {
		return errors.Join(err, os.Remove(dir))
	}
	info := map[string]any{
		"path":     path,
		"mimeType": block.MIMEType,
		"size":     len(block.Data),
		"sha256":   fmt.Sprintf("%x", sha256.Sum256(block.Data)),
	}
	if err = json.NewEncoder(stdout).Encode(info); err != nil {
		return errors.Join(fmt.Errorf("print image metadata: %w", err), os.Remove(path), os.Remove(dir))
	}
	return nil
}
