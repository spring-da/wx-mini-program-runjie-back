package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runjie-sofa-interface/internal/api"
	"runjie-sofa-interface/internal/config"
	"runjie-sofa-interface/internal/storage"
	"runjie-sofa-interface/internal/store"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--healthcheck" {
		if err := checkReadiness("http://127.0.0.1:8080/readyz"); err != nil {
			slog.Error("API is not ready", "error", err)
			os.Exit(1)
		}
		return
	}
	if e := run(); e != nil {
		slog.Error("server stopped", "error", e)
		os.Exit(1)
	}
}

func checkReadiness(url string) error {
	client := http.Client{Timeout: 3 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("readiness endpoint returned %s", response.Status)
	}
	return nil
}

func run() error {
	if e := config.LoadDotEnv(".env"); e != nil {
		return e
	}
	c, e := config.Load()
	if e != nil {
		return e
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var repo store.Repository
	if c.DatabaseURL != "" {
		dbctx, done := context.WithTimeout(ctx, 20*time.Second)
		open := store.OpenPostgres
		if c.Env == "production" {
			open = store.OpenRuntimePostgres
		}
		db, err := open(dbctx, c.DatabaseURL)
		done()
		if err != nil {
			return err
		}
		repo = db
		defer repo.Close()
		cleanupCtx, stopCleanup := context.WithCancel(ctx)
		cleanupDone := make(chan struct{})
		go func() {
			defer close(cleanupDone)
			cleanSessions(cleanupCtx, db)
		}()
		defer func() {
			stopCleanup()
			<-cleanupDone
		}()
	} else {
		repo = store.NewMemory()
		defer repo.Close()
		slog.Warn("development memory store enabled; records are reset on restart")
	}
	s := api.New(c, repo, storage.New(c))
	server := &http.Server{Addr: c.Listen, Handler: s.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 16}
	listener, e := net.Listen("tcp", c.Listen)
	if e != nil {
		return fmt.Errorf("无法监听 %s，请检查端口是否被其他进程占用：%w", c.Listen, e)
	}
	defer listener.Close()
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		stop, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_ = server.Shutdown(stop)
	}()
	slog.Info("server ready", "address", c.Listen, "environment", c.Env, "storage", c.Storage)
	e = server.Serve(listener)
	if errors.Is(e, http.ErrServerClosed) {
		<-shutdownDone
		return nil
	}
	return e
}

func cleanSessions(ctx context.Context, db *store.Postgres) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		operation, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := db.DeleteExpiredSessions(operation)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("expired session cleanup failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
