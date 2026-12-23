package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// toolsListed ends every usage error about a tool: it says where the tools are listed.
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
		fmt.Fprintln(stderr, toolText(result))
		return statusError{code: exitFailure}
	}
	if _, err := fmt.Fprintln(stdout, toolText(result)); err != nil {
		return fmt.Errorf("tool %s: print result: %w", name, err)
	}
	return nil
}

// toolText returns the text of result's content blocks, one block to a line.
func toolText(result stepmcp.ToolResult) string {
	texts := make([]string, 0, len(result.Content))
	for _, block := range result.Content {
		texts = append(texts, block.Text)
	}
	return strings.Join(texts, "\n")
}
