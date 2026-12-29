package main

import (
	"context"
	"crypto/tls"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sentra/internal/server"
	"sentra/web"
)

var version = "0.3.0-dev"

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	cfg := server.Config{
		Listen:    env("SENTRA_LISTEN", ":443"),
		DataDir:   env("SENTRA_DATA", "/var/lib/sentra"),
		VMURL:     env("SENTRA_VM_URL", "http://127.0.0.1:8428"),
		PublicURL: os.Getenv("SENTRA_PUBLIC_URL"),
		AgentsDir: env("SENTRA_AGENTS_DIR", "/opt/sentra/agents"),
		AdminPass: os.Getenv("SENTRA_ADMIN_PASSWORD"),
		Version:   version,
	}
	if len(os.Args) > 1 {
		if len(os.Args) != 3 || os.Args[1] != "reset-2fa" {
			log.Fatal("использование: sentra-server reset-2fa ЛОГИН")
		}
		if err := server.ResetTwoFactor(cfg.DataDir, os.Args[2]); err != nil {
			log.Fatal(err)
		}
		log.Printf("Двухфакторная проверка сброшена: %s", os.Args[2])
		return
	}
	if h := os.Getenv("SENTRA_CERT_HOSTS"); h != "" {
		for _, x := range strings.Split(h, ",") {
			cfg.CertHosts = append(cfg.CertHosts, strings.TrimSpace(x))
		}
	}
	s, cert, err := server.New(cfg, web.FS())
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s.StartPollers(ctx)
	s.StartInet(ctx)
	s.StartEngine(ctx.Done())
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           s.Handler(),
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{*cert}, MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	log.Printf("Sentra %s слушает %s, отпечаток ключа sha256//%s", version, cfg.Listen, s.Pin())
	go func() {
		<-ctx.Done() // SIGTERM от docker stop: дорабатываем текущие запросы и выходим
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	if err := srv.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
	log.Print("Sentra остановлена")
}
