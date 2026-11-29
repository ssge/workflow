package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/ssge/workflow/db"
	"github.com/ssge/workflow/internal/amqp"
	"github.com/ssge/workflow/internal/clock"
	"github.com/ssge/workflow/internal/engine"
	"github.com/ssge/workflow/internal/httpapi"
	"github.com/ssge/workflow/ui"
)

type config struct {
	driver, connection, address string
	runners                     int
	lease, poll                 time.Duration
	amqp                        amqp.Config
}

func main() {
	cfg, err := configFromEnv(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", cfg.address)
	if err != nil {
		log.Fatal(err)
	}
	if err := serve(ctx, cfg, listener); err != nil {
		log.Fatal(err)
	}
}

func configFromEnv(getenv func(string) string) (config, error) {
	cfg := config{
		driver:     getenv("WORKFLOW_DATABASE_DRIVER"),
		connection: getenv("WORKFLOW_DATABASE_CONNECTION"),
		address:    getenv("WORKFLOW_HTTP_ADDRESS"),
		runners:    1,
		lease:      30 * time.Second,
		poll:       250 * time.Millisecond,
	}
	if cfg.driver != "sqlite" && cfg.driver != "postgres" {
		return config{}, errors.New("WORKFLOW_DATABASE_DRIVER must be sqlite or postgres")
	}
	if cfg.connection == "" {
		return config{}, errors.New("WORKFLOW_DATABASE_CONNECTION is required")
	}
	if cfg.address == "" {
		cfg.address = ":8080"
	}
	if value := getenv("WORKFLOW_RUNNER_COUNT"); value != "" {
		count, err := strconv.Atoi(value)
		if err != nil || count < 1 {
			return config{}, errors.New("WORKFLOW_RUNNER_COUNT must be a positive integer")
		}
		cfg.runners = count
	}
	if value := getenv("WORKFLOW_RUNNER_LEASE"); value != "" {
		lease, err := time.ParseDuration(value)
		if err != nil || lease < time.Millisecond {
			return config{}, errors.New("WORKFLOW_RUNNER_LEASE must be at least 1ms")
		}
		cfg.lease = lease
	}
	if value := getenv("WORKFLOW_RUNNER_POLL"); value != "" {
		poll, err := time.ParseDuration(value)
		if err != nil || poll <= 0 {
			return config{}, errors.New("WORKFLOW_RUNNER_POLL must be positive")
		}
		cfg.poll = poll
	}
	cfg.amqp = amqp.Config{
		URL:                getenv("WORKFLOW_AMQP_URL"),
		InputQueue:         getenvDefault(getenv, "WORKFLOW_AMQP_INPUT_QUEUE", "workflow.commands"),
		DeadLetterExchange: getenvDefault(getenv, "WORKFLOW_AMQP_DEAD_LETTER_EXCHANGE", "workflow.commands.dlx"),
		DeadLetterQueue:    getenvDefault(getenv, "WORKFLOW_AMQP_DEAD_LETTER_QUEUE", "workflow.commands.dead"),
	}
	if cfg.amqp.URL != "" && cfg.amqp.InputQueue == cfg.amqp.DeadLetterQueue {
		return config{}, errors.New("WORKFLOW_AMQP_INPUT_QUEUE and WORKFLOW_AMQP_DEAD_LETTER_QUEUE must differ")
	}
	return cfg, nil
}

func getenvDefault(getenv func(string) string, key, fallback string) string {
	if value := getenv(key); value != "" {
		return value
	}
	return fallback
}

func serve(ctx context.Context, cfg config, listener net.Listener) (result error) {
	defer listener.Close()
	database, err := db.Open(cfg.driver, cfg.connection)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	pool, err := database.DB()
	if err != nil {
		return fmt.Errorf("open database pool: %w", err)
	}
	defer func() {
		if err := pool.Close(); err != nil {
			result = errors.Join(result, fmt.Errorf("close database pool: %w", err))
		}
	}()
	if err := db.Migrate(ctx, database); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	if cfg.amqp.URL != "" {
		if err := amqp.Declare(ctx, cfg.amqp); err != nil {
			return fmt.Errorf("declare AMQP topology: %w", err)
		}
	}

	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return fmt.Errorf("create runner identity: %w", err)
	}
	workflowClock := clock.Real{}
	runtimeStore := db.NewRuntimeStore(database, func() int64 { return workflowClock.Now().UnixMilli() })
	workflowEngine := engine.New(runtimeStore, workflowClock)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	runnerErrors := make(chan error, cfg.runners)
	var runners sync.WaitGroup
	for i := 0; i < cfg.runners; i++ {
		runner, err := workflowEngine.NewRunner(fmt.Sprintf("%x-%d", nonce, i), cfg.lease)
		if err != nil {
			return fmt.Errorf("configure runner: %w", err)
		}
		runners.Add(1)
		go func() {
			defer runners.Done()
			if err := runner.Run(runCtx, cfg.poll); err != nil && !errors.Is(err, context.Canceled) {
				runnerErrors <- err
			}
		}()
	}

	consumerErrors := make(chan error, 1)
	var consumer sync.WaitGroup
	if cfg.amqp.URL != "" {
		amqpConsumer := amqp.NewConsumer(cfg.amqp, httpapi.NewBrokerHandler(workflowEngine), slog.Default())
		consumer.Add(1)
		go func() {
			defer consumer.Done()
			if err := amqpConsumer.Run(runCtx); err != nil {
				consumerErrors <- err
			}
		}()
	}

	server := &http.Server{
		Handler:           routes(httpapi.NewHandler(workflowEngine)),
		ReadHeaderTimeout: 5 * time.Second,
	}
	serveErrors := make(chan error, 1)
	go func() {
		serveErrors <- server.Serve(listener)
	}()

	select {
	case <-ctx.Done():
	case err := <-serveErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			result = fmt.Errorf("serve HTTP: %w", err)
		}
	case err := <-runnerErrors:
		result = fmt.Errorf("runner stopped: %w", err)
	case err := <-consumerErrors:
		result = fmt.Errorf("AMQP consumer stopped: %w", err)
	}
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		result = errors.Join(result, fmt.Errorf("shut down HTTP server: %w", err))
	}
	runners.Wait()
	consumer.Wait()
	return result
}

// routes serves the embedded UI under /ui/ next to the public API. Every
// other path, including unknown /v1 routes, stays with the API handler.
func routes(api http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(ui.Prefix, ui.Handler())
	mux.Handle("/ui", http.RedirectHandler(ui.Prefix, http.StatusMovedPermanently))
	mux.Handle("/", api)
	return mux
}
