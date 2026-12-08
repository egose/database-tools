package backupserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-co-op/gocron/v2"
)

type server struct {
	ctx      context.Context
	config   config
	username [sha256.Size]byte
	password [sha256.Size]byte
	csrf     string

	schedules map[string]gocron.Job
	refresh   chan struct{}
	monitor   sync.WaitGroup
	workers   sync.WaitGroup

	mu        sync.RWMutex
	storages  map[string]storageStatus
	databases map[string]checkStatus
	active    map[string]job
	lastRuns  map[string]job
	history   []job
}

// Run loads the configuration and serves the dashboard until ctx is canceled.
func Run(ctx context.Context, configPath, listenAddress string) error {
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	if listenAddress != "" {
		cfg.ListenAddress = listenAddress
	}
	username := os.Getenv(adminUsernameEnv)
	if username == "" {
		username = defaultUsername
	}
	password := os.Getenv(adminPasswordEnv)
	if strings.TrimSpace(password) == "" || strings.ContainsAny(username, ":\r\n") {
		return errors.New("set BACKUPSERVER__ADMIN_PASSWORD and use a valid Basic auth username")
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := newServer(ctx, cfg, username, password)
	handler, err := s.handler()
	if err != nil {
		return err
	}
	scheduler, err := s.registerSchedules()
	if err != nil {
		return err
	}
	defer func() {
		if err := scheduler.Shutdown(); err != nil {
			slog.Error("shut down backup scheduler", "error", err)
		}
	}()
	listener, err := net.Listen("tcp", cfg.ListenAddress)
	if err != nil {
		return err
	}
	httpServer := &http.Server{
		Handler: handler, BaseContext: func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute,
	}
	scheduler.Start()
	s.monitor.Go(s.monitorLoop)
	served := make(chan error, 1)
	go func() { served <- httpServer.Serve(listener) }()
	slog.Info("backup dashboard listening", "address", listener.Addr().String())

	var serveErr error
	select {
	case serveErr = <-served:
	case <-ctx.Done():
	}
	cancel()
	shutdownCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		serveErr = errors.Join(serveErr, err, httpServer.Close())
	}
	// A cron callback or HTTP handler may have been submitting a job as
	// cancellation happened. Synchronize with submissions before waiting.
	s.mu.Lock()
	s.mu.Unlock()
	s.workers.Wait()
	s.monitor.Wait()
	return serveErr
}

func newServer(ctx context.Context, cfg config, username, password string) *server {
	return &server{
		ctx: ctx, config: cfg,
		username: sha256.Sum256([]byte(username)), password: sha256.Sum256([]byte(password)),
		csrf: rand.Text(), refresh: make(chan struct{}, 1),
		schedules: make(map[string]gocron.Job), storages: make(map[string]storageStatus),
		databases: make(map[string]checkStatus), active: make(map[string]job), lastRuns: make(map[string]job),
	}
}

func (s *server) registerSchedules() (gocron.Scheduler, error) {
	scheduler, err := gocron.NewScheduler(gocron.WithLocation(time.UTC))
	if err != nil {
		return nil, fmt.Errorf("create backup scheduler: %w", err)
	}
	for name, schedule := range s.config.Schedules {
		expression := "CRON_TZ=" + schedule.TimeZone + " " + strings.TrimSpace(schedule.Cron)
		scheduled, err := scheduler.NewJob(gocron.CronJob(expression, false), gocron.NewTask(func() {
			s.submitScheduledBackup(name, schedule)
		}), gocron.WithName(name))
		if err != nil {
			_ = scheduler.Shutdown()
			return nil, fmt.Errorf("schedule %q: %w", name, err)
		}
		s.schedules[name] = scheduled
	}
	return scheduler, nil
}
