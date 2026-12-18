// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bryanwweber/ebook-manager/internal/adept"
	"github.com/bryanwweber/ebook-manager/internal/library"
)

type config struct {
	inbox, library, activation string
	interval                   time.Duration
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func loadConfig() (config, error) {
	seconds, err := strconv.ParseFloat(env("EBOOK_POLL_SECONDS", "5"), 64)
	interval := time.Duration(seconds * float64(time.Second))
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || interval <= 0 {
		return config{}, errors.New("EBOOK_POLL_SECONDS must be positive, finite and representable as a duration")
	}
	activation := env("EBOOK_ACTIVATION", "~/.config/ebook-manager/activation")
	if strings.HasPrefix(activation, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return config{}, err
		}
		activation = filepath.Join(home, activation[2:])
	}
	return config{
		inbox:      env("EBOOK_INBOX", "data/inbox"),
		library:    env("EBOOK_LIBRARY", "data/library"),
		activation: activation,
		interval:   interval,
	}, nil
}

func main() {
	addr := flag.String("listen", ":8080", "HTTP listen address")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *addr); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, addr string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	for _, dir := range []string{cfg.library, cfg.inbox} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	db, err := library.Open(cfg.library)
	if err != nil {
		return err
	}
	defer db.Close()
	root, err := os.OpenRoot(cfg.library)
	if err != nil {
		return err
	}
	defer root.Close()
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: routes(root, db), ReadHeaderTimeout: 10 * time.Second}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	worker := inbox{cfg: cfg, db: db, fulfill: adept.Fulfill}
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.watch(ctx)
	}()
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	log.Printf("Serving /opds on %s", listener.Addr())
	select {
	case err = <-served:
		cancel()
	case <-ctx.Done():
		shutdown, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		err = server.Shutdown(shutdown)
	}
	<-done
	return err
}
