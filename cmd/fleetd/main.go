// fleetd is the fleet control server.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Ahngbeom/fleet-control/internal/app"
	"github.com/Ahngbeom/fleet-control/internal/broker"
)

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func duration(log *slog.Logger, key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		log.Error("invalid duration", "key", key, "value", v)
		os.Exit(2)
	}
	return d
}

func main() {
	level := slog.LevelInfo
	if os.Getenv("FLEET_LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	cfg := app.Config{
		HTTPAddr:    env("FLEET_HTTP_ADDR", ":8080"),
		GRPCAddr:    env("FLEET_GRPC_ADDR", ":9090"),
		BrokerURL:   env("FLEET_MQTT_URL", "tcp://localhost:1883"),
		RedisAddr:   os.Getenv("FLEET_REDIS_ADDR"),
		DatabaseURL: os.Getenv("FLEET_DATABASE_URL"),
		JWTSecret:   os.Getenv("FLEET_JWT_SECRET"),
		Users:       os.Getenv("FLEET_USERS"),
		TokenTTL:    duration(log, "FLEET_TOKEN_TTL", time.Hour),
		StaleAfter:  duration(log, "FLEET_STALE_AFTER", 5*time.Second),
		TLSCert:     os.Getenv("FLEET_GRPC_TLS_CERT"),
		TLSKey:      os.Getenv("FLEET_GRPC_TLS_KEY"),
	}
	if cfg.JWTSecret == "" || cfg.Users == "" {
		log.Error("FLEET_JWT_SECRET and FLEET_USERS are required; there are no built-in credentials")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if addr := os.Getenv("FLEET_EMBEDDED_BROKER"); addr != "" {
		b, err := broker.Start(addr)
		if err != nil {
			log.Error("embedded broker", "err", err)
			os.Exit(1)
		}
		defer b.Close()
		cfg.BrokerURL = b.URL
		log.Warn("using the embedded MQTT broker, which accepts any client; not for production", "url", b.URL)
	}

	a, err := app.Start(ctx, cfg, log)
	if err != nil {
		log.Error("start failed", "err", err)
		os.Exit(1)
	}
	if err := a.Wait(ctx); err != nil {
		log.Error("server stopped", "err", err)
		os.Exit(1)
	}
	log.Info("fleetd stopped")
}
