package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/Morditux/llm-memory/internal/bootstrap"
	"github.com/Morditux/llm-memory/internal/config"
	"github.com/Morditux/llm-memory/internal/ui"
)

func (a app) cmdUI(ctx context.Context, args []string) error {
	fs := a.newFlagSet("ui")
	flags := config.Register(fs)
	addr := fs.String("addr", "127.0.0.1:8765", "listen address")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	st, cfg, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	logger := slog.New(slog.NewTextHandler(a.stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	eng, err := bootstrap.NewEngine(st, cfg, logger)
	if err != nil {
		return err
	}
	var searcher ui.Searcher = st
	if eng != nil {
		searcher = eng
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", *addr, err)
	}
	allowRemote := !isLoopbackListenAddr(ln.Addr().String())
	if allowRemote {
		logger.Warn("web UI has no user authentication; bind to loopback (127.0.0.1) or place behind an authenticating reverse proxy", "addr", ln.Addr().String())
	}
	fmt.Fprintf(a.stdout, "llm-memory UI listening on http://%s\n", ln.Addr().String())
	srv := &http.Server{
		Handler:           ui.NewHandlerWithOptions(st, searcher, ui.Options{AllowRemoteHost: allowRemote}),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
