// Command desktop-service runs only inside scripts/test-linux-desktop.
// Controls travel over inherited pipes, never through the page's HTTP origin.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

const login = "capture@example.invalid"

func epoch() time.Time { return time.Unix(0, 0) }

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "desktop service failed")
		os.Exit(1)
	}
}

func run() (err error) {
	path, err := pgtest.Temporary()
	if err != nil {
		return fmt.Errorf("create fixture: %w", err)
	}
	db, err := store.Open(context.Background(), path)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	reader := store.NewReader(path)
	defer func() { err = errors.Join(err, reader.Close()) }()
	client, err := tmuxctl.New(tmuxctl.Server{Socket: os.Getenv("HOME") + "/tmux"})
	if err != nil {
		return fmt.Errorf("create tmux client: %w", err)
	}
	fx := newFixture(db)
	handler, err := server.New(server.Config{
		Logins: []string{login}, HostName: captureHost, Home: os.Getenv("HOME"), Web: os.DirFS("page"),
		TabDir: os.Getenv("ORRERY_TEST_TAB_DIR"),
		Tmux:   client, Push: &push.Store{}, Sessions: reader, Devices: fx,
		HandlerOptions: []connect.HandlerOption{connect.WithInterceptors(fx)},
	})
	if err != nil {
		return fmt.Errorf("create handler: %w", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(server.HeaderLogin) == "" {
			r.Header.Set(server.HeaderLogin, login)
		}
		handler.ServeHTTP(w, r)
	}))
	defer srv.Close()
	defer srv.CloseClientConnections()
	out := json.NewEncoder(os.Stdout)
	if writeErr := out.Encode(srv.URL); writeErr != nil {
		return fmt.Errorf("write origin: %w", writeErr)
	}
	in := json.NewDecoder(os.Stdin)
	for {
		var cmd command
		if err = in.Decode(&cmd); errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("decode control: %w", err)
		}
		data, ok := fx.control(cmd)
		if writeErr := out.Encode(map[string]any{"ok": ok, "data": data}); writeErr != nil {
			return fmt.Errorf("write result: %w", writeErr)
		}
	}
}
