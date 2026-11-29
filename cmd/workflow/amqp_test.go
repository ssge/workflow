package main

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestAMQPConfigFromEnv(t *testing.T) {
	values := map[string]string{
		"WORKFLOW_DATABASE_DRIVER":     "sqlite",
		"WORKFLOW_DATABASE_CONNECTION": "workflow.db",
	}
	getenv := func(key string) string { return values[key] }
	cfg, err := configFromEnv(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.amqp.URL != "" {
		t.Fatal("AMQP must be disabled when WORKFLOW_AMQP_URL is unset")
	}
	values["WORKFLOW_AMQP_URL"] = "amqp://guest:guest@127.0.0.1:5672/test"
	cfg, err = configFromEnv(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.amqp.URL != values["WORKFLOW_AMQP_URL"] || cfg.amqp.InputQueue != "workflow.commands" ||
		cfg.amqp.DeadLetterExchange != "workflow.commands.dlx" || cfg.amqp.DeadLetterQueue != "workflow.commands.dead" {
		t.Fatalf("AMQP URL or topology defaults are wrong: input=%q dlx=%q dead=%q",
			cfg.amqp.InputQueue, cfg.amqp.DeadLetterExchange, cfg.amqp.DeadLetterQueue)
	}

	values["WORKFLOW_AMQP_INPUT_QUEUE"] = "custom.commands"
	values["WORKFLOW_AMQP_DEAD_LETTER_EXCHANGE"] = "custom.dlx"
	values["WORKFLOW_AMQP_DEAD_LETTER_QUEUE"] = "custom.dead"
	cfg, err = configFromEnv(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.amqp.URL != values["WORKFLOW_AMQP_URL"] || cfg.amqp.InputQueue != "custom.commands" ||
		cfg.amqp.DeadLetterExchange != "custom.dlx" || cfg.amqp.DeadLetterQueue != "custom.dead" {
		t.Fatalf("AMQP URL or topology overrides are wrong: input=%q dlx=%q dead=%q",
			cfg.amqp.InputQueue, cfg.amqp.DeadLetterExchange, cfg.amqp.DeadLetterQueue)
	}
}

func TestServeFailsWhenAMQPBrokerUnavailable(t *testing.T) {
	broker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	brokerURL := "amqp://guest:guest@" + broker.Addr().String() + "/"
	if err := broker.Close(); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{
		"WORKFLOW_DATABASE_DRIVER":     "sqlite",
		"WORKFLOW_DATABASE_CONNECTION": filepath.Join(t.TempDir(), "workflow.db"),
		"WORKFLOW_AMQP_URL":            brokerURL,
	}
	cfg, err := configFromEnv(func(key string) string { return values[key] })
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, listener) }()
	select {
	case err := <-done:
		if err == nil || ctx.Err() != nil {
			t.Fatalf("serve returned %v (context: %v), want a startup error for the unavailable broker", err, ctx.Err())
		}
	case <-ctx.Done():
		t.Fatal("serve did not fail startup with an unavailable configured broker")
	}
}
