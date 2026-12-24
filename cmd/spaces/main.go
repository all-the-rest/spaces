package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/all-the-rest/spaces/internal/config"
	"github.com/all-the-rest/spaces/internal/core"
	"github.com/all-the-rest/spaces/internal/httpapi"
	"github.com/all-the-rest/spaces/internal/mcp"
	"github.com/all-the-rest/spaces/internal/ui"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("configuration error", "err", err)
		os.Exit(1)
	}
	app, err := core.New(cfg)
	if err != nil {
		slog.Error("startup error", "err", err)
		os.Exit(1)
	}
	defer app.Close()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	app.StartScheduler(ctx)

	authenticate := func(r *http.Request) (core.Principal, error) {
		auth := r.Header.Get("Authorization")
		if len(auth) > 7 && auth[:7] == "Bearer " {
			return app.AuthenticateAPIKey(auth[7:])
		}
		if c, err := r.Cookie("spaces_session"); err == nil {
			return app.AuthenticateSession(c.Value)
		}
		return core.Principal{}, core.ErrForbidden
	}

	srv := &httpapi.Server{
		App: app,
		MCP: mcp.Handler(app, authenticate),
		UI:  ui.Handler(),
	}
	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 18,
	}
	go func() {
		slog.Info("spaces listening", "addr", cfg.Addr, "data_dir", cfg.DataDir)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http server error", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	shutdownCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	_ = httpServer.Shutdown(shutdownCtx)
}
