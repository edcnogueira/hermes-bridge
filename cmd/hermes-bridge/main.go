package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jamillosantos/logctx"
	"go.uber.org/zap"

	"github.com/edcnogueira/hermes-bridge/internal/bridge"
	"github.com/edcnogueira/hermes-bridge/internal/config"
	"github.com/edcnogueira/hermes-bridge/internal/logging"
	"github.com/edcnogueira/hermes-bridge/internal/transport/mcptransport"
	"github.com/edcnogueira/hermes-bridge/internal/transport/pluginapi"
)

var version = "dev"

func main() {
	cfg, err := config.Load(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	logger, err := logging.New(cfg.LogLevel)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := logctx.Initialize(logctx.WithDefaultLogger(logger)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx = logctx.WithLogger(ctx, logger)

	if err := run(ctx, cfg); err != nil {
		logctx.Error(ctx, "hermes-bridge stopped with error", zap.Error(err))
		_ = logger.Sync()
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg config.Config) error {
	b, err := bridge.New(bridge.Options{
		DataDir:        cfg.DataDir,
		FilesDir:       cfg.FilesDir,
		HermesBin:      cfg.HermesBin,
		NotifyTarget:   cfg.NotifyTarget,
		CommandTimeout: cfg.CommandTimeout,
	})
	if err != nil {
		return err
	}
	servers := []*http.Server{
		{Addr: cfg.PluginAddr, Handler: pluginapi.Handler(b, cfg.PluginToken), ReadHeaderTimeout: 10 * time.Second},
		{Addr: cfg.MCPAddr, Handler: mcptransport.New(b, mcptransport.Options{Version: version}).HTTPHandler(cfg.MCPToken), ReadHeaderTimeout: 10 * time.Second},
	}
	logctx.Info(ctx, "hermes-bridge starting",
		zap.String("version", version),
		zap.String("plugin_api", "http://"+cfg.PluginAddr),
		zap.String("mcp", "http://"+cfg.MCPAddr+"/mcp"),
		zap.String("data_dir", cfg.DataDir),
		zap.String("files_dir", cfg.FilesDir),
		zap.String("notify_target", cfg.NotifyTarget))

	errCh := make(chan error, len(servers))
	for _, srv := range servers {
		go func() { errCh <- srv.ListenAndServe() }()
	}

	select {
	case err = <-errCh:
		err = fmt.Errorf("http server failed: %w", err)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, srv := range servers {
		if srv.Shutdown(shutdownCtx) != nil {
			_ = srv.Close()
		}
	}
	return err
}
