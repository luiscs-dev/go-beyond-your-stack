// Command server is the entry point for the pathfinder HTTP service.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"pathfinder/internal/advisor"
	"pathfinder/internal/gap"
	"pathfinder/internal/httpapi"
	"pathfinder/internal/planner"
	"pathfinder/internal/profile"
	"pathfinder/internal/skills"
	"pathfinder/internal/store"
)

const (
	defaultAddr         = ":8080"
	defaultDataPath     = "data/profiles.json"
	maxRequestBodyBytes = 1 << 20 // 1 MiB
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(logger)
	if err := run(logger); err != nil {
		logger.Error("server exited with error", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	graph, err := skills.Load()
	if err != nil {
		return fmt.Errorf("load skills: %w", err)
	}

	dataPath := os.Getenv("PATHFINDER_DATA_PATH")
	if dataPath == "" {
		dataPath = defaultDataPath
	}
	addr := os.Getenv("PATHFINDER_ADDR")
	if addr == "" {
		addr = defaultAddr
	}

	overlay, err := planner.LoadOverlay(graph)
	if err != nil {
		return fmt.Errorf("load overlay: %w", err)
	}

	st := store.NewJSONStore(dataPath)
	profSvc := profile.NewService(st, graph)
	gapAnalyzer := gap.NewAnalyzer(graph)
	pathBuilder := planner.NewBuilder(graph, overlay)

	llmCfg := advisor.NewConfigFromEnv()
	logger.Info("llm config",
		"key_set", llmCfg.APIKey != "",
		"model", llmCfg.Model,
		"base_url_set", llmCfg.BaseURL != "")
	llmAdvisor := advisor.NewLLMAdvisor(llmCfg, graph)

	kwAdvisor := advisor.NewKeywordAdvisor(graph, overlay)
	adv := advisor.NewFallbackAdvisor(llmAdvisor, kwAdvisor)
	apiHandler := httpapi.LimitRequestBody(maxRequestBodyBytes, httpapi.NewHandler(profSvc, gapAnalyzer, pathBuilder, planner.RealClock{}, adv))

	srv := &http.Server{
		Addr:              addr,
		Handler:           apiHandler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGINT)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting server", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("listen and serve: %w", err)
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutting down server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("server shutdown: %w", err)
		}
		return <-errCh
	}
}
