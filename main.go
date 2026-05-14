// Package main bootstraps hookhub: a pluggable webhook gateway that fans
// inbound events (Bugly, …) out to Feishu bots.
//
// Adding a new source: implement webhook.Source in its own subpackage, then
// register it in the `sources` slice below — no other plumbing changes needed.
package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"hookhub/internal/config"
	"hookhub/internal/logger"
	"hookhub/internal/notifier/feishu"
	"hookhub/internal/server"
	"hookhub/internal/webhook"
	"hookhub/internal/webhook/bugly"
)

func main() {
	envFile := flag.String("env-file", "", "Optional .env file to load before starting")
	flag.Parse()

	// Bootstrap logger (stdout only) — replaced after config loads.
	bootLog := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(bootLog)

	if *envFile != "" {
		m, err := config.LoadEnvFile(*envFile)
		if err != nil {
			bootLog.Error("failed to load env file", "path", *envFile, "err", err.Error())
			os.Exit(2)
		}
		config.ApplyToProcess(m, false)
		bootLog.Info("loaded env file", "path", *envFile, "vars", len(m))
	}

	appCfg, err := config.FromEnv(nil)
	if err != nil {
		bootLog.Error("invalid configuration", "err", err.Error())
		os.Exit(2)
	}

	// Real logger: stdout + optional rotating file.
	var (
		logWriter io.Writer = os.Stdout
		rotWriter *logger.RotatingWriter
	)
	if appCfg.Log.Dir != "" {
		rw, err := logger.NewRotatingWriter(
			appCfg.Log.Dir, "hookhub",
			int64(appCfg.Log.MaxSizeMB)*1024*1024,
			appCfg.Log.MaxDays,
		)
		if err != nil {
			bootLog.Error("failed to init log file", "err", err.Error())
			os.Exit(2)
		}
		rotWriter = rw
		logWriter = io.MultiWriter(os.Stdout, rw)
		bootLog.Info("log file enabled",
			"dir", appCfg.Log.Dir,
			"maxSizeMB", appCfg.Log.MaxSizeMB,
			"maxDays", appCfg.Log.MaxDays)
	}
	handler := logger.NewFormattedHandler(logWriter, &logger.FormatOptions{
		DateFormat: appCfg.Log.DateFormat,
	})
	log := slog.New(handler)
	slog.SetDefault(log)

	// Silence gin's built-in writers; run in release unless GIN_MODE overrides.
	if os.Getenv("GIN_MODE") == "" {
		gin.SetMode(gin.ReleaseMode)
	}
	gin.DefaultWriter = io.Discard
	gin.DefaultErrorWriter = io.Discard

	// ---------------------- Register webhook sources ----------------------
	// Each source loads its own config (BUGLY_*, GITHUB_*, …) and brings its
	// own notifier wiring. This keeps server/ and webhook/ entirely generic.
	httpClient := &http.Client{Timeout: 10 * time.Second}
	feishuClient := feishu.NewClient(httpClient, log.With("tag", "feishu"))

	buglyCfg, err := bugly.LoadConfig(nil)
	if err != nil {
		log.Error("invalid bugly config", "err", err.Error())
		os.Exit(2)
	}
	sources := []webhook.Source{
		bugly.NewSource(buglyCfg, feishuClient, log.With("tag", "bugly")),
		// Future sources go here, e.g.:
		// github.NewSource(githubCfg, feishuClient, log.With("tag", "github")),
		// sentry.NewSource(sentryCfg, feishuClient, log.With("tag", "sentry")),
	}

	engine := server.NewEngine(sources, log)

	addr := ":" + strconv.Itoa(appCfg.Server.Port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           engine,
		ReadHeaderTimeout: 10 * time.Second,
	}

	srvLog := log.With("tag", "server")

	serveErr := make(chan error, 1)
	go func() {
		srvLog.Info("server starting", "addr", addr, "sources", sourceNames(sources))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case s := <-sigCh:
		srvLog.Info("shutdown signal received", "signal", s.String())
	case err, ok := <-serveErr:
		if ok && err != nil {
			srvLog.Error("server error", "err", err.Error())
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	if rotWriter != nil {
		_ = rotWriter.Close()
	}
	srvLog.Info("server stopped")
}

func sourceNames(sources []webhook.Source) []string {
	out := make([]string, len(sources))
	for i, s := range sources {
		out[i] = s.Name()
	}
	return out
}
