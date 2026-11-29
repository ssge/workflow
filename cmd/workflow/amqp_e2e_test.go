//go:build e2e

package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"
	"github.com/ssge/workflow/internal/application"
	"github.com/ssge/workflow/internal/testdb"
)

func TestAMQPE2E(t *testing.T) {
	brokerURL := os.Getenv("WORKFLOW_TEST_AMQP_URL")
	if brokerURL == "" {
		t.Fatal("real AMQP is required for AMQP e2e; set WORKFLOW_TEST_AMQP_URL")
	}
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			t.Parallel()
			connection := filepath.Join(t.TempDir(), "workflow.db")
			if backend == "postgres" {
				dsn := os.Getenv("WORKFLOW_TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Fatal("PostgreSQL is required for AMQP e2e; set WORKFLOW_TEST_POSTGRES_DSN")
				}
				connection = testdb.PostgresSchema(t, dsn)
			}
			var nonce [8]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				t.Fatal(err)
			}
			input := fmt.Sprintf("workflow.e2e.%x", nonce)
			dlx, dead := input+".dlx", input+".dead"
			values := map[string]string{
				"WORKFLOW_DATABASE_DRIVER":           backend,
				"WORKFLOW_DATABASE_CONNECTION":       connection,
				"WORKFLOW_RUNNER_COUNT":              "2",
				"WORKFLOW_RUNNER_POLL":               "25ms",
				"WORKFLOW_AMQP_URL":                  brokerURL,
				"WORKFLOW_AMQP_INPUT_QUEUE":          input,
				"WORKFLOW_AMQP_DEAD_LETTER_EXCHANGE": dlx,
				"WORKFLOW_AMQP_DEAD_LETTER_QUEUE":    dead,
			}
			cfg, err := configFromEnv(func(key string) string { return values[key] })
			if err != nil {
				t.Fatal(err)
			}

			conn, err := amqp091.DialConfig(brokerURL, amqp091.Config{Dial: amqp091.DefaultDial(3 * time.Second)})
			if err != nil {
				t.Fatalf("connect test publisher: %v", err)
			}
			t.Cleanup(func() { _ = conn.CloseDeadline(time.Now().Add(time.Second)) })
			t.Cleanup(func() {
				for _, queue := range []string{input, dead} {
					ch, err := conn.Channel()
					if err == nil {
						_, err = ch.QueueDelete(queue, false, false, false)
						_ = ch.Close()
					}
					if err != nil {
						t.Errorf("delete queue %s: %v", queue, err)
					}
				}
				ch, err := conn.Channel()
				if err == nil {
					err = ch.ExchangeDelete(dlx, false, false)
					_ = ch.Close()
				}
				if err != nil {
					t.Errorf("delete dead-letter exchange: %v", err)
				}
			})

			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			baseURL := "http://" + listener.Addr().String()
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			done := make(chan struct{})
			var serveErr error
			go func() {
				serveErr = serve(ctx, cfg, listener)
				close(done)
			}()
			t.Cleanup(func() {
				cancel()
				select {
				case <-done:
					if serveErr != nil {
						t.Errorf("workflow server: %v", serveErr)
					}
				case <-time.After(5 * time.Second):
					t.Error("workflow server did not stop on cancellation")
					_ = listener.Close()
				}
			})

			// Check the server's own declaration; the test publisher never creates topology.
			amqpE2EPoll(t, ctx, done, "server-declared queue and subscription", func() bool {
				ch, err := conn.Channel()
				if err != nil {
					t.Fatal(err)
				}
				defer ch.Close()
				state, err := ch.QueueInspect(input)
				if err != nil {
					var brokerErr *amqp091.Error
					if errors.As(err, &brokerErr) && brokerErr.Code == amqp091.NotFound {
						return false
					}
					t.Fatal(err)
				}
				return state.Consumers > 0
			})
			publisher, err := conn.Channel()
			if err != nil {
				t.Fatal(err)
			}
			if err := publisher.Confirm(false); err != nil {
				t.Fatal(err)
			}
			publish := func(key, kind string, payload any) {
				t.Helper()
				body, err := json.Marshal(map[string]any{
					"schemaVersion": 1, "key": key, "kind": kind, "target": map[string]any{}, "payload": payload,
				})
				if err != nil {
					t.Fatal(err)
				}
				confirm, err := publisher.PublishWithDeferredConfirmWithContext(ctx, "", input, true, false, amqp091.Publishing{
					ContentType: "application/json", DeliveryMode: amqp091.Persistent, Body: body,
				})
				if err != nil {
					t.Fatal(err)
				}
				if ok, err := confirm.WaitContext(ctx); err != nil || !ok {
					t.Fatalf("confirm %s publish: confirmed=%v error=%v", kind, ok, err)
				}
			}
			client := &http.Client{Timeout: 3 * time.Second}
			const bpmn = `<definitions xmlns="http://www.omg.org/spec/BPMN/20100524/MODEL">
			  <process id="broker_e2e" isExecutable="true">
			    <startEvent id="start"/><endEvent id="end"/>
			    <sequenceFlow id="flow" sourceRef="start" targetRef="end"/>
			  </process>
			</definitions>`
			publish("deploy/amqp", "Deploy", map[string]any{"files": []map[string]string{{"name": "broker.bpmn", "content": bpmn}}})
			deployed := amqpE2EOutcome(t, ctx, done, client, baseURL, "deploy/amqp")
			var version struct {
				ProcessKey string `json:"processKey"`
				Version    int64  `json:"version"`
			}
			if err := json.Unmarshal(deployed.Result, &version); err != nil || version.ProcessKey != "broker_e2e" || version.Version != 1 {
				t.Fatalf("deploy result = %s (decode error: %v)", deployed.Result, err)
			}

			publish("start/amqp", "Start", map[string]any{"processKey": version.ProcessKey, "variables": map[string]string{"origin": "amqp"}})
			started := amqpE2EOutcome(t, ctx, done, client, baseURL, "start/amqp")
			var created struct {
				InstanceID string `json:"instanceId"`
				ProcessKey string `json:"processKey"`
				Version    int64  `json:"version"`
			}
			if err := json.Unmarshal(started.Result, &created); err != nil || created.InstanceID == "" ||
				created.ProcessKey != version.ProcessKey || created.Version != version.Version {
				t.Fatalf("start result = %s (decode error: %v)", started.Result, err)
			}
			var instance application.Instance
			if !amqpE2EGet(t, ctx, client, baseURL+"/v1/instances/"+url.PathEscape(created.InstanceID), &instance) {
				t.Fatalf("started instance %q is not readable", created.InstanceID)
			}
			var variables map[string]string
			if err := json.Unmarshal(instance.Variables, &variables); err != nil || variables["origin"] != "amqp" ||
				instance.InstanceID != created.InstanceID || instance.ProcessKey != version.ProcessKey || instance.Version != version.Version {
				t.Fatalf("instance = %+v (variable decode error: %v)", instance, err)
			}
		})
	}
}

func amqpE2EOutcome(t *testing.T, ctx context.Context, done <-chan struct{}, client *http.Client, baseURL, key string) application.Operation {
	t.Helper()
	var operation application.Operation
	amqpE2EPoll(t, ctx, done, "terminal operation "+key, func() bool {
		operation = application.Operation{}
		if !amqpE2EGet(t, ctx, client, baseURL+"/v1/operations/by-key/"+url.PathEscape(key), &operation) || operation.Status == "PENDING" {
			return false
		}
		if operation.Status != "SUCCEEDED" || operation.OperationID == "" || operation.Error != nil || len(operation.Result) == 0 {
			t.Fatalf("operation for %q did not succeed: %+v", key, operation)
		}
		return true
	})
	return operation
}

func amqpE2EGet(t *testing.T, ctx context.Context, client *http.Client, endpoint string, target any) bool {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNotFound:
		_, _ = io.Copy(io.Discard, response.Body)
		return false
	case http.StatusOK:
		if err := json.NewDecoder(response.Body).Decode(target); err != nil {
			t.Fatal(err)
		}
		return true
	default:
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("GET %s: HTTP %d: %s", endpoint, response.StatusCode, body)
		return false
	}
}

func amqpE2EPoll(t *testing.T, ctx context.Context, done <-chan struct{}, what string, ready func() bool) {
	t.Helper()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-done:
			t.Fatalf("workflow server stopped before %s", what)
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", what, ctx.Err())
		case <-ticker.C:
		}
	}
}
