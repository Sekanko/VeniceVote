package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Sekanko/VeniceVote/internal/config"
	"github.com/Sekanko/VeniceVote/internal/server"
	"github.com/Sekanko/VeniceVote/internal/store"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "health" {
		os.Exit(health())
	}
	if err := run(); err != nil {
		slog.Error("serwer zatrzymany", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()
	if cfg.BackupDir != "" {
		if err := os.MkdirAll(cfg.BackupDir, 0o700); err != nil {
			return err
		}
		st.ErasedLog = filepath.Join(cfg.BackupDir, "usuniete-konta.jsonl")
		if err := st.ReplayErasures(ctx); err != nil {
			return err
		}
		backups := make(chan struct{})
		go func() {
			defer close(backups)
			st.KeepBackups(ctx, cfg.BackupDir, cfg.BackupDays)
		}()
		defer func() { stop(); <-backups }() // baza zamyka się dopiero po przerwaniu kopii
	}

	handler, err := server.New(ctx, cfg, st)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      time.Minute, // nie dotyczy WebSocketów, one mają własny termin
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    32 << 10,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	slog.Info("VeniceVote działa", "addr", cfg.Addr, "url", cfg.PublicURL)

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

// health to kontrola dla Dockera: obraz nie ma powłoki ani curla.
func health() int {
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8082"
	}
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1" + addr[strings.LastIndex(addr, ":"):] + "/api/health")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
