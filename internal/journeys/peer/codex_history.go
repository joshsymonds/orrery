package peer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/engine/transport"
)

// The Codex peer keeps each thread's items under CODEX_HOME, where Codex keeps its threads, so that a later process
// resuming the thread lists them. An item keeps its type and ids, never its text.
const (
	historyDir  = "journey-peer"
	historyExt  = ".jsonl"
	privateDir  = 0o700
	privateFile = 0o600
)

// RecordCodexHistory attaches to thread, in the Codex home home, the history an earlier Codex process would have
// recorded: one user message for each client id, oldest first. A Codex peer that later resumes thread under home
// lists them through thread/items/list, so the production driver reconciles them as prompts the thread already took.
// It keeps no prompt text and touches nothing outside home.
func RecordCodexHistory(home, thread string, clientIDs ...string) error {
	items := make([]codexItem, 0, len(clientIDs))
	for _, clientID := range clientIDs {
		id, err := transport.RandomUUID()
		if err != nil {
			return fmt.Errorf("peer: codex item id: %w", err)
		}
		items = append(items, codexItem{Type: userItem, ID: id + "-user", ClientID: clientID})
	}
	return appendHistory(home, thread, items)
}

// appendHistory adds items to the end of thread's history under home.
func appendHistory(home, thread string, items []codexItem) error {
	if len(items) == 0 {
		return nil
	}
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	for _, item := range items {
		if err := encoder.Encode(codexItem{Type: item.Type, ID: item.ID, ClientID: item.ClientID}); err != nil {
			return fmt.Errorf("peer: encode codex history: %w", err)
		}
	}
	return inHistory(home, thread, true, func(root *os.Root, name string) error {
		file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_APPEND, privateFile)
		if err != nil {
			return fmt.Errorf("peer: open codex history: %w", err)
		}
		if _, err = file.Write(data.Bytes()); err != nil {
			err = fmt.Errorf("peer: write codex history: %w", err)
		}
		return errors.Join(err, file.Close())
	})
}

// readHistory returns thread's recorded items under home, oldest first. A thread never recorded has none.
func readHistory(home, thread string) ([]codexItem, error) {
	var items []codexItem
	err := inHistory(home, thread, false, func(root *os.Root, name string) error {
		data, err := root.ReadFile(name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("peer: read codex history: %w", err)
		}
		for line := range bytes.Lines(data) {
			var item codexItem
			if json.Unmarshal(line, &item) != nil || item.Type == "" {
				return errors.New("peer: codex history holds an unreadable item")
			}
			items = append(items, item)
		}
		return nil
	})
	return items, err
}

// inHistory runs use on the history directory under home, confined to it, with the name of thread's history file.
// create makes a missing directory; otherwise a missing directory is an empty history and use does not run.
func inHistory(home, thread string, create bool, use func(*os.Root, string) error) (retErr error) {
	if !filepath.IsAbs(home) {
		return errors.New("peer: codex needs an absolute CODEX_HOME for its threads")
	}
	if !validThread(thread) {
		return errors.New("peer: codex thread id is not a file name")
	}
	base, openErr := os.OpenRoot(home)
	if openErr != nil {
		return fmt.Errorf("peer: open codex home: %w", openErr)
	}
	defer func() { retErr = errors.Join(retErr, base.Close()) }()
	if create {
		if err := base.MkdirAll(historyDir, privateDir); err != nil {
			return fmt.Errorf("peer: make codex history directory: %w", err)
		}
	}
	root, err := base.OpenRoot(historyDir)
	if !create && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("peer: open codex history directory: %w", err)
	}
	return errors.Join(use(root, thread+historyExt), root.Close())
}

// validThread reports whether thread can name its history file: a name with no path separator.
func validThread(thread string) bool {
	return thread != "" && thread != "." && thread != ".." && !strings.ContainsAny(thread, "/\\\x00")
}
