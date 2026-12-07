package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"

	"github.com/l3ssthanthree/avito_labs/internal/config"
	"github.com/l3ssthanthree/avito_labs/internal/container"
)

func main() { os.Exit(run(context.Background())) }

func run(ctx context.Context) int {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", "trip-service", "trace_id", "", "span_id", "")
	cfg, err := config.Load()
	if err != nil {
		logger.Error("load configuration", "error", err)
		return 1
	}
	signalCtx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	app, err := container.New(signalCtx, cfg)
	if err != nil {
		logger.Error("initialize service", "error", err)
		return 1
	}
	var listenConfig net.ListenConfig
	httpListener, err := listenConfig.Listen(signalCtx, "tcp", cfg.HTTP.Addr)
	if err != nil {
		app.Logger.Error("listen for HTTP requests", "error", err)
		closeApp(ctx, app, cfg.ShutdownTimeout)
		return 1
	}
	rpcListener, err := listenConfig.Listen(signalCtx, "tcp", cfg.GRPC.Addr)
	if err != nil {
		_ = httpListener.Close()
		app.Logger.Error("listen for gRPC requests", "error", err)
		closeApp(ctx, app, cfg.ShutdownTimeout)
		return 1
	}
	serverErrors := make(chan error, 2)
	app.Start(ctx)
	go func() { serverErrors <- app.Server.Serve(httpListener) }()
	go func() { serverErrors <- app.RPC.Serve(rpcListener) }()
	app.Logger.Info("servers started", "http_address", httpListener.Addr().String(), "grpc_address", rpcListener.Addr().String())
	failed := false
	select {
	case <-signalCtx.Done():
		app.Logger.Info("shutdown signal received")
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, grpc.ErrServerStopped) {
			app.Logger.Error("server failed", "error", err)
			failed = true
		}
	}
	shutdownCtx, cancel := context.WithTimeout(ctx, cfg.ShutdownTimeout)
	defer cancel()
	if err := app.Shutdown(shutdownCtx); err != nil {
		app.Logger.Error("stop service components", "error", err)
		return 1
	}
	app.Logger.Info("service stopped")
	if failed {
		return 1
	}
	return 0
}

func closeApp(ctx context.Context, app *container.Container, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := app.Close(ctx); err != nil {
		app.Logger.Warn("close service components", "error", err)
	}
}
