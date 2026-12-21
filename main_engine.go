//go:build !windows

package main

// On Linux (and anything not Windows) this program is the headless
// Markedsloggen engine – see headless.go. The Windows desktop program is
// built from the same code with GOOS=windows.

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	data := flag.String("data", envOr("MARKEDSLOGGEN_DATA", "/data"), "folder with the market database")
	listen := flag.String("listen", envOr("MARKEDSLOGGEN_LISTEN", ":8080"), "address for /health and /v1/status")
	health := flag.Bool("healthcheck", false, "ask the running engine whether it is well (for Docker) and exit")
	version := flag.Bool("version", false, "print the version and exit")
	finn := flag.String("finn-base", os.Getenv("MARKEDSLOGGEN_FINN_BASE"), "FINN's address (for tests against a fake FINN)")
	stopWait := flag.Duration("stop-wait", 90*time.Second, "how long to wait for collection to stop on shutdown")
	flag.Parse()

	switch {
	case *version:
		fmt.Println(engineVersion)
		return
	case *health:
		os.Exit(healthCheck(*listen))
	}
	if *finn != "" {
		finnBase = *finn
	}

	h, err := newHeadless(*data, os.Getenv("MARKEDSLOGGEN_VEGVESEN_KEY"), os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot open the database:", err)
		os.Exit(1)
	}
	// MARKEDSLOGGEN_PAUSED=true/false in engine.env decides at every start
	// (e.g. paused while another PC still collects from the same address)
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MARKEDSLOGGEN_PAUSED"))) {
	case "1", "true", "yes":
		h.setPaused(true)
	case "0", "false", "no":
		h.setPaused(false)
	}
	if c := os.Getenv("MARKEDSLOGGEN_CATEGORIES"); strings.TrimSpace(c) != "" {
		h.setCategories(c)
	}
	srv := &http.Server{Addr: *listen, Handler: h.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			h.logf("Web port %s: %v", *listen, err)
			os.Exit(1)
		}
	}()
	h.Start()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	s := <-sig
	h.logf("Got %v", s)
	h.Shutdown(*stopWait)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
	h.logf("Engine %s stopped.", engineVersion)
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
