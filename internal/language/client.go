package language

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type rpc map[string]any

type diagnostic struct {
	Range struct {
		Start struct {
			Line      int `json:"line"`
			Character int `json:"character"`
		} `json:"start"`
	} `json:"range"`
	Message  string `json:"message"`
	Severity int    `json:"severity"`
}

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
	Params struct {
		URI         string       `json:"uri"`
		Diagnostics []diagnostic `json:"diagnostics"`
		Items       []struct {
			Section string `json:"section"`
		} `json:"items"`
	} `json:"params"`
	Result struct {
		Capabilities struct {
			DiagnosticProvider any `json:"diagnosticProvider"`
		} `json:"capabilities"`
		Items []diagnostic `json:"items"`
	} `json:"result"`
}

const (
	uriKey            = "uri"
	paramsKey         = "params"
	docKey            = "textDocument"
	methodKey         = "method"
	diagnosticRequest = 2
	severityWarning   = 2
)

type client struct {
	in       *bufio.Reader
	out      io.Writer
	spec     server
	uri      string
	deadline func(time.Time) error
}

func diagnose(
	ctx context.Context,
	dir string,
	env map[string]string,
	bin string,
	spec server,
	path string,
) (string, error) {
	content, err := os.ReadFile(path) // #nosec G304 -- canonical edit inside the project.
	if err != nil {
		return "", fmt.Errorf("read edit: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(
		ctx,
		bin,
		spec.Command[1:]...) // #nosec G204 -- resolved project server and its configured argv.
	cmd.Dir = dir
	cmd.Env = entries(env)
	cmd.WaitDelay = time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("server stdout: %w", err)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return "", fmt.Errorf("server stdin: %w", err)
	}
	if err = cmd.Start(); err != nil {
		return "", fmt.Errorf("start %s: %w", bin, err)
	}
	defer func() {
		_ = in.Close()
		cancel()
		_ = cmd.Wait() //nolint:errcheck // The client just canceled the server after reading its response.
	}()
	c := client{in: bufio.NewReader(out), out: in, spec: spec, uri: fileURI(path)}
	if pipe, ok := out.(*os.File); ok {
		c.deadline = pipe.SetReadDeadline
	}
	return c.run(fileURI(dir), string(content))
}

func fileURI(path string) string { return (&url.URL{Scheme: "file", Path: path}).String() }

func (c client) send(payload rpc) error {
	payload["jsonrpc"] = "2.0"
	data, err := json.Marshal(payload)
	if err == nil {
		_, err = fmt.Fprintf(c.out, "Content-Length: %d\r\n\r\n%s", len(data), data)
	}
	if err != nil {
		return fmt.Errorf("send LSP request: %w", err)
	}
	return nil
}

func (c client) read() (message, error) {
	var msg message
	size := 0
	for {
		line, err := c.in.ReadString('\n')
		if err != nil {
			return msg, fmt.Errorf("%s LSP stream: %w", c.spec.Command[0], err)
		}
		if line == "\r\n" {
			break
		}
		if value, ok := strings.CutPrefix(line, "Content-Length:"); ok {
			size, err = strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				return msg, fmt.Errorf("parse length: %w", err)
			}
		}
	}
	if size <= 0 || size > 64<<20 {
		return msg, fmt.Errorf("invalid LSP message length %d", size)
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(c.in, data); err != nil {
		return msg, fmt.Errorf("read LSP message: %w", err)
	}
	if err := json.Unmarshal(data, &msg); err != nil {
		return msg, fmt.Errorf("decode LSP message: %w", err)
	}
	return msg, nil
}

func (c client) initialize(root string) error {
	init := rpc{
		"processId":             os.Getpid(),
		"rootUri":               root,
		"workspaceFolders":      []rpc{{uriKey: root, "name": "project"}},
		"initializationOptions": c.spec.InitializationOptions,
		"capabilities": rpc{
			"window":    rpc{"workDoneProgress": c.spec.SettleMillis > 0},
			"workspace": rpc{"configuration": true, "workspaceFolders": true},
			docKey:      rpc{"diagnostic": rpc{}, "publishDiagnostics": rpc{}},
		},
	}
	return c.send(rpc{"id": 1, methodKey: "initialize", paramsKey: init})
}
func (c client) run(root, text string) (string, error) {
	if err := c.initialize(root); err != nil {
		return "", err
	}
	return c.receive(root, text)
}

func (c client) receive(root, text string) (string, error) {
	waiting := false
	for {
		msg, err := c.read()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if items, ok := c.report(msg); ok {
			if len(items) == 0 && c.settling() {
				waiting = true
				continue
			}
			return render(items), nil
		}
		switch {
		case msg.Method == "$/progress":
			if waiting {
				c.settling()
			}
		case msg.Method != "" && msg.ID != nil:
			err = c.reply(msg, root)
		case msg.Method != "":
			continue
		case msg.Error != nil:
			return "", fmt.Errorf("LSP request: %s", msg.Error.Message)
		case string(msg.ID) == "1":
			err = c.open(text, msg.Result.Capabilities.DiagnosticProvider != nil)
		}
		if err != nil {
			return "", err
		}
	}
}

func (c client) open(text string, pull bool) error {
	if err := c.send(rpc{methodKey: "initialized", paramsKey: rpc{}}); err != nil {
		return err
	}
	if c.spec.Settings != nil {
		if err := c.send(
			rpc{methodKey: "workspace/didChangeConfiguration", paramsKey: rpc{"settings": c.spec.Settings}},
		); err != nil {
			return err
		}
	}
	doc := rpc{uriKey: c.uri, "languageId": c.spec.Language, "version": 1, "text": text}
	if err := c.send(rpc{methodKey: "textDocument/didOpen", paramsKey: rpc{docKey: doc}}); err != nil {
		return err
	}
	if pull {
		return c.pull()
	}
	return nil
}

func (c client) pull() error {
	return c.send(
		rpc{"id": diagnosticRequest, methodKey: "textDocument/diagnostic", paramsKey: rpc{docKey: rpc{uriKey: c.uri}}},
	)
}

func (c client) reply(msg message, root string) error {
	var result any
	switch msg.Method {
	case "workspace/configuration":
		values := make([]any, len(msg.Params.Items))
		for i, item := range msg.Params.Items {
			values[i] = c.spec.Settings
			if item.Section != "" {
				values[i] = c.spec.Settings[item.Section]
			}
		}
		result = values
	case "workspace/workspaceFolders":
		result = []rpc{{uriKey: root, "name": "project"}}
	}
	return c.send(rpc{"id": msg.ID, "result": result})
}

func render(items []diagnostic) string {
	var lines []string
	for _, item := range items {
		if item.Severity > severityWarning {
			continue
		}
		start := item.Range.Start
		lines = append(lines, fmt.Sprintf("%d:%d %s", start.Line+1, start.Character+1, item.Message))
	}
	return strings.Join(lines, "\n")
}

// Some servers initially report no diagnostics while loading the workspace.
// Keep listening for published diagnostics during the configured grace period.
func (c client) settling() bool {
	if c.spec.SettleMillis <= 0 {
		return false
	}
	return c.deadline == nil || c.deadline(time.Now().Add(time.Duration(c.spec.SettleMillis)*time.Millisecond)) == nil
}

func (c client) report(msg message) ([]diagnostic, bool) {
	if msg.Method == "textDocument/publishDiagnostics" && msg.Params.URI == c.uri {
		return msg.Params.Diagnostics, true
	}
	if msg.Method == "" && msg.Error == nil && string(msg.ID) == "2" {
		return msg.Result.Items, true
	}
	return nil, false
}
