// fleetmgr-store keeps each delivery host's encrypted bundle and serves the
// newest one: anyone may read, the maintainer and CI may add versions, and
// nothing is overwritten or deleted. It serves plain HTTP on the socket
// systemd passes it, behind cloudflared, which ends TLS.
//
//	fleetmgr-store -config <file>          serve
//	fleetmgr-store -config <file> -prune   keep each id's newest versions, remove the rest
//
// The configuration file is JSON; see internal/store/config.go. It is built
// with the standard library and go-oidc only, none of fleetmgr's own
// dependencies.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/store"
)

func main() {
	configPath := flag.String("config", "", "the configuration file (JSON)")
	prune := flag.Bool("prune", false, "prune the store to the configured number of versions per id, then exit")
	flag.Parse()
	if *configPath == "" || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: fleetmgr-store -config <file> [-prune]")
		os.Exit(2)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(log)
	if err := run(*configPath, *prune, log); err != nil {
		log.Error("fleetmgr-store", "error", err.Error())
		os.Exit(1)
	}
}

func run(configPath string, prune bool, log *slog.Logger) error {
	cfg, err := store.LoadConfig(configPath)
	if err != nil {
		return err
	}
	if prune {
		return store.Prune(cfg.DataDir, cfg.PruneKeep, time.Now())
	}
	srv, err := store.New(cfg, log)
	if err != nil {
		return err
	}
	l, err := store.Listener(cfg)
	if err != nil {
		return err
	}
	hs := srv.HTTPServer()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		hs.Shutdown(shutdown)
	}()
	log.Info("serving", "hostname", cfg.Hostname, "data_dir", cfg.DataDir, "tokens", cfg.OIDC != nil)
	if err := hs.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
