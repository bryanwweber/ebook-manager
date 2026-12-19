// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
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
	inbox, library, database, covers, activation string
	interval                                     time.Duration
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
	root := env("EBOOK_LIBRARY", "data/library")
	cfg := config{
		inbox:      env("EBOOK_INBOX", "data/inbox"),
		library:    root,
		database:   env("EBOOK_DATABASE", filepath.Join(root, "library.db")),
		covers:     env("EBOOK_COVERS", filepath.Join(root, "covers")),
		activation: env("EBOOK_ACTIVATION", "~/.config/ebook-manager/activation"),
		interval:   interval,
	}
	for _, path := range []*string{&cfg.inbox, &cfg.library, &cfg.database, &cfg.covers, &cfg.activation} {
		if strings.HasPrefix(*path, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return config{}, err
			}
			*path = filepath.Join(home, (*path)[2:])
		}
	}
	return cfg, nil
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
	var proxies []string
	for name := range strings.SplitSeq(os.Getenv("EBOOK_TRUSTED_PROXIES"), ",") {
		if name = strings.TrimSpace(name); name != "" {
			ips, err := net.LookupHost(name)
			if err != nil {
				return fmt.Errorf("EBOOK_TRUSTED_PROXIES: %w", err)
			}
			proxies = append(proxies, ips...)
		}
	}
	for _, dir := range []string{cfg.inbox, cfg.library} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	db, err := library.Open(cfg.database, cfg.covers)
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
	server := &http.Server{Handler: routes(root, db, proxies...), ReadHeaderTimeout: 10 * time.Second}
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
