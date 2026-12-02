// Package app wires the server together. cmd/fleetd and the end-to-end tests
// both start it from here, so the tests run the same wiring production does.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"

	"github.com/Ahngbeom/fleet-control/internal/adapter"
	"github.com/Ahngbeom/fleet-control/internal/api"
	"github.com/Ahngbeom/fleet-control/internal/auth"
	"github.com/Ahngbeom/fleet-control/internal/control"
	"github.com/Ahngbeom/fleet-control/internal/domain"
	"github.com/Ahngbeom/fleet-control/internal/ingest"
	"github.com/Ahngbeom/fleet-control/internal/link"
	"github.com/Ahngbeom/fleet-control/internal/mission"
	"github.com/Ahngbeom/fleet-control/internal/obs"
	"github.com/Ahngbeom/fleet-control/internal/state"
)

type Config struct {
	HTTPAddr  string
	GRPCAddr  string
	BrokerURL string
	// RedisAddr and DatabaseURL are optional. Empty means in-memory, which
	// loses everything on restart and is meant for trying the server out.
	RedisAddr   string
	DatabaseURL string
	JWTSecret   string
	Users       string
	TokenTTL    time.Duration
	StaleAfter  time.Duration
	// TLSCert and TLSKey enable TLS on the gRPC listener when both are set.
	TLSCert string
	TLSKey  string
}

type App struct {
	Auth     *auth.Authenticator
	HTTPAddr string
	GRPCAddr string

	stop func()
	done chan error
}

// Start brings the server up and returns once both listeners are bound.
func Start(ctx context.Context, cfg Config, log *slog.Logger) (*App, error) {
	users, err := auth.ParseUsers(cfg.Users)
	if err != nil {
		return nil, fmt.Errorf("users: %w", err)
	}
	authn, err := auth.NewAuthenticator(cfg.JWTSecret, users, cfg.TokenTTL)
	if err != nil {
		return nil, err
	}

	var cleanup []func()
	closeAll := func() {
		for i := len(cleanup) - 1; i >= 0; i-- {
			cleanup[i]()
		}
	}
	fail := func(err error) (*App, error) {
		closeAll()
		return nil, err
	}

	var robots state.Store = state.NewMemory()
	if cfg.RedisAddr != "" {
		rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr})
		cleanup = append(cleanup, func() { rdb.Close() })
		if err := rdb.Ping(ctx).Err(); err != nil {
			return fail(fmt.Errorf("redis: %w", err))
		}
		robots = state.NewRedis(rdb)
	}

	var missions mission.Store = mission.NewMemory()
	if cfg.DatabaseURL != "" {
		pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
		if err != nil {
			return fail(fmt.Errorf("postgres: %w", err))
		}
		cleanup = append(cleanup, pool.Close)
		pg, err := mission.NewPostgres(ctx, pool)
		if err != nil {
			return fail(fmt.Errorf("postgres schema: %w", err))
		}
		missions = pg
	}
	log.Info("storage", "robots_in_redis", cfg.RedisAddr != "", "missions_in_postgres", cfg.DatabaseURL != "")

	metrics := obs.New()
	service := control.NewService(missions, robots, log)
	service.OnStatus(func(s domain.MissionStatus) { metrics.MissionStatus.WithLabelValues(string(s)).Inc() })
	links := link.NewServer(service, authn, log)
	links.OnCount(func(n int) { metrics.LinkedRobots.Set(float64(n)) })
	service.SetDispatcher(links)

	grpcOpts := []grpc.ServerOption{
		// Pings find a robot that vanished without closing its connection,
		// such as one that drove out of Wi-Fi range.
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 15 * time.Second, Timeout: 5 * time.Second}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 5 * time.Second, PermitWithoutStream: true}),
	}
	if cfg.TLSCert != "" && cfg.TLSKey != "" {
		creds, err := credentials.NewServerTLSFromFile(cfg.TLSCert, cfg.TLSKey)
		if err != nil {
			return fail(fmt.Errorf("grpc tls: %w", err))
		}
		grpcOpts = append(grpcOpts, grpc.Creds(creds))
	} else {
		log.Warn("gRPC is running without TLS; robot tokens travel in clear text")
	}
	grpcServer := grpc.NewServer(grpcOpts...)
	link.Register(grpcServer, links)

	grpcLis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		return fail(fmt.Errorf("grpc listen: %w", err))
	}
	httpLis, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		grpcLis.Close()
		return fail(fmt.Errorf("http listen: %w", err))
	}

	ingestCtx, cancelIngest := context.WithCancel(context.WithoutCancel(ctx))
	mqttClient, err := ingest.New(adapter.DefaultRegistry(), robots, metrics, log).
		Connect(ingestCtx, cfg.BrokerURL, "fleetd-"+grpcLis.Addr().String())
	if err != nil {
		cancelIngest()
		grpcLis.Close()
		httpLis.Close()
		return fail(err)
	}

	httpServer := &http.Server{
		Handler:           api.New(authn, robots, service, links, metrics, log, cfg.StaleAfter).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	a := &App{Auth: authn, HTTPAddr: httpLis.Addr().String(), GRPCAddr: grpcLis.Addr().String(), done: make(chan error, 2)}
	go func() { a.done <- grpcServer.Serve(grpcLis) }()
	go func() {
		if err := httpServer.Serve(httpLis); !errors.Is(err, http.ErrServerClosed) {
			a.done <- err
		}
	}()
	a.stop = func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		httpServer.Shutdown(shutdownCtx)
		// Robot streams never end on their own, so GracefulStop would wait
		// forever.
		grpcServer.Stop()
		mqttClient.Disconnect(250)
		cancelIngest()
		closeAll()
	}
	log.Info("fleetd started", "http", a.HTTPAddr, "grpc", a.GRPCAddr, "broker", cfg.BrokerURL)
	return a, nil
}

// Wait blocks until ctx is canceled or a listener fails, then shuts down.
func (a *App) Wait(ctx context.Context) error {
	defer a.stop()
	select {
	case <-ctx.Done():
		return nil
	case err := <-a.done:
		return err
	}
}

func (a *App) Stop() { a.stop() }
