// Command cozychat runs the CozyChat server: the HTTP API under /api/ and, in
// production, the embedded web UI at the root.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"ianjohnson.dev/cozychat/internal/chat"
	"ianjohnson.dev/cozychat/internal/config"
	"ianjohnson.dev/cozychat/internal/persona"
	"ianjohnson.dev/cozychat/internal/server"
	"ianjohnson.dev/cozychat/internal/ui"
)

func main() {
	port := flag.Uint("port", 5090, "port to listen on")
	flag.Parse()

	if err := run(*port); err != nil {
		fmt.Fprintln(os.Stderr, "cozychat:", err)
		os.Exit(1)
	}
}

// xdgDataDir returns $XDG_DATA_HOME, defaulting to ~/.local/share per the XDG
// base directory standard.
func xdgDataDir() (string, error) {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share"), nil
}

func run(port uint) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	dataDir, err := xdgDataDir()
	if err != nil {
		return err
	}
	dbPath := filepath.Join(dataDir, "cozychat", "cozychat.db")
	personasDir := filepath.Join(dataDir, "cozychat", "personas")
	skillsDir := filepath.Join(dataDir, "cozychat", "skills")

	if err := persona.EnsureDefault(personasDir); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	chats, err := chat.NewService(ctx, cfg, dbPath, personasDir, skillsDir)
	if err != nil {
		return err
	}
	defer chats.Shutdown()

	server := server.New(chats, personasDir, ui.FS())

	httpServer := &http.Server{
		Addr:    fmt.Sprintf(":%d", port),
		Handler: server.Handler(),
	}

	serverErr := make(chan error, 1)
	go func() {
		serverErr <- httpServer.ListenAndServe()
	}()

	fmt.Printf("cozychat listening on http://localhost:%d\n", port)

	select {
	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return httpServer.Shutdown(shutdownCtx)
}
