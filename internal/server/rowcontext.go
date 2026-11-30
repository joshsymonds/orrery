package server

import (
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/conversation"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// contextCache serves the context figure of a row's transcript to the Sessions lists. A transcript is read once per
// change: its entry holds the size and modification time it had when it was read, and a later call reads it again
// only when either differs. The cache is shared by the calls of one server, and its methods are safe for concurrent
// calls.
type contextCache struct {
	// read reads the context figure of the transcript at path. It is a seam: a test counts its calls, and a server
	// reads with readTranscriptContext.
	read func(path string) (conversation.Context, error)
	// mu guards entries. It is held while a transcript is read, so two calls that want the same changed transcript
	// read it once.
	mu      sync.Mutex
	entries map[string]contextEntry
}

// contextEntry is one transcript as it was when it was read: its size and modification time, and its figure, or
// readable false when the read failed. A failed read is kept like a figure, so the transcript is not read again until
// it changes.
type contextEntry struct {
	size     int64
	modTime  time.Time
	figure   conversation.Context
	readable bool
}

// newContextCache returns an empty cache that reads transcripts through read.
func newContextCache(read func(path string) (conversation.Context, error)) *contextCache {
	return &contextCache{read: read, entries: map[string]contextEntry{}}
}

// readTranscriptContext reads the context figure of the transcript at path, as conversation.ReadEnd reads a figure.
func readTranscriptContext(path string) (conversation.Context, error) {
	conv, _, err := conversation.ReadEnd(path, 0)
	if err != nil {
		return conversation.Context{}, fmt.Errorf("read transcript context: %w", err)
	}
	return conv.Context, nil
}

// figure returns the context figure of the transcript at path, as a row serves it. It returns nil when path is empty,
// or when the transcript is missing or unreadable on this host. A failed read is not reported: the row carries no
// figure, and the list still answers.
func (c *contextCache) figure(path string) *orreryv1.ConversationContext {
	if path == "" {
		return nil
	}
	// The stat comes before the read, so an entry's size and modification time are never newer than its figure: a
	// transcript that grows during the read is read again by the next call.
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[path]
	if !ok || entry.size != info.Size() || !entry.modTime.Equal(info.ModTime()) {
		figure, readErr := c.read(path)
		entry = contextEntry{size: info.Size(), modTime: info.ModTime(), figure: figure, readable: readErr == nil}
		c.entries[path] = entry
	}
	if !entry.readable {
		return nil
	}
	return &orreryv1.ConversationContext{Tokens: entry.figure.Tokens, Window: entry.figure.Window}
}
