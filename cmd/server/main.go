// Command server runs PEX (Prediction EXchange).
//
//	ADMIN_PASSWORD  password for the "admin" user (unset = no admin login)
//	DATA_DIR        where state.json lives (default ./data)
//	PORT            HTTP port (default 3000)
//	HOST            interface (default 127.0.0.1; 0.0.0.0 for LAN/Tailscale)
//	ALLOW_ORIGINS   comma-separated origins that may call the API
//	                (default https://rookie100100.github.io, the Pages frontend)
package main

import (
	"context"
	"flag"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"qtrading"
	"qtrading/internal/engine"
	"qtrading/internal/server"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	dev := flag.Bool("dev", false, "serve public/ from disk")
	flag.Parse()
	var pub fs.FS = os.DirFS("public")
	if !*dev {
		pub, _ = fs.Sub(qtrading.Public, "public")
	}
	if f, err := os.OpenFile(filepath.Join(env("DATA_DIR", "./data"), "orders.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		engine.OrderLog = f
	}
	srv, err := server.New(server.Config{
		DataDir:       env("DATA_DIR", "./data"),
		AdminPassword: os.Getenv("ADMIN_PASSWORD"),
		Public:        pub,
		AllowOrigins:  strings.Split(env("ALLOW_ORIGINS", "https://rookie100100.github.io"), ","),
	})
	if err != nil {
		log.Fatalf("startup: %v", err)
	}
	addr := net.JoinHostPort(env("HOST", "127.0.0.1"), env("PORT", "3000"))
	hs := &http.Server{Addr: addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := hs.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen: %v", err)
		}
	}()
	log.Printf("PEX (Prediction EXchange) on http://%s (pid %d)", addr, os.Getpid())
	// Heartbeat, so a hard kill (which leaves no trace) can be dated from the log.
	go func() {
		for range time.Tick(10 * time.Minute) {
			log.Printf("alive")
		}
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	log.Printf("shutting down: got %v", <-sig)
	srv.Close() // ends streams and saves
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	hs.Shutdown(ctx)
	log.Printf("saved; bye")
}
