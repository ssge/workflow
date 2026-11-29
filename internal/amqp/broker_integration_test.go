package amqp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"
	"github.com/ssge/workflow/db"
	"github.com/ssge/workflow/db/store"
	"github.com/ssge/workflow/internal/application"
	"github.com/ssge/workflow/internal/clock"
	"github.com/ssge/workflow/internal/engine"
	"github.com/ssge/workflow/internal/httpapi"
	"github.com/ssge/workflow/internal/testdb"
	"gorm.io/gorm"
)

func TestBrokerL3(t *testing.T) {
	brokerURL := os.Getenv("WORKFLOW_TEST_AMQP_URL")
	if brokerURL == "" {
		t.Skip("set WORKFLOW_TEST_AMQP_URL to run real AMQP L3 contracts")
	}
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			dsn := os.Getenv("WORKFLOW_TEST_POSTGRES_DSN")
			if backend == "postgres" && dsn == "" {
				t.Skip("set WORKFLOW_TEST_POSTGRES_DSN to run PostgreSQL L3 contracts")
			}
			for _, tc := range []struct {
				name string
				run  func(*testing.T, *brokerHarness)
			}{
				{"L3_kill_after_persist_before_ack", killBeforeAck},
				{"L3_invalid_envelope_dead_letters", invalidDeadLetters},
				{"L3_transient_db_error_redelivers", transientRedelivery},
				{"L3_http_lookup_by_key", lookupByKey},
				{"reconnect_after_connection_loss", reconnectAfterLoss},
			} {
				t.Run(tc.name, func(t *testing.T) {
					tc.run(t, newBrokerHarness(t, backend, dsn, brokerURL))
				})
			}
		})
	}
}

func killBeforeAck(t *testing.T, h *brokerHarness) {
	const key = "deploy-crash"
	body := deployEnvelope(t, key, "end")
	cfg := h.cfg
	var disconnect func()
	cfg.URL, disconnect = consumerLink(t, h.cfg.URL)
	persisted := make(chan httpapi.DeliveryResult, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	firstRun := startConsumer(t, h.ctx, cfg, receiveFunc(func(ctx context.Context, body []byte) httpapi.DeliveryResult {
		result := h.receiver.Receive(ctx, body)
		select {
		case persisted <- result:
		case <-ctx.Done():
		}
		<-release
		return result
	}))
	h.publish(t, body)
	first := await(t, h.ctx, persisted, "first durable admission")
	operationID := acceptedID(t, first)
	pending, err := h.engine.GetOperationByKey(h.ctx, key)
	must(t, err)
	if pending.OperationID != operationID || pending.Status != "PENDING" || pending.Result != nil {
		t.Fatalf("before ack: operation = %+v, want pending %s", pending, operationID)
	}
	h.count(t, &db.Operation{}, 1)
	h.count(t, &db.Definition{}, 0)

	// No result has reached the adapter. Sever the socket before releasing it.
	disconnect()
	firstRun.cancel()
	// Read the redelivery while the first receiver is still blocked.
	redelivery := h.take(t, h.cfg.InputQueue)
	if !bytes.Equal(redelivery.Body, body) || !redelivery.Redelivered || redelivery.DeliveryMode != amqp091.Persistent {
		t.Fatalf("requeued after disconnect: body=%q redelivered=%v mode=%d", redelivery.Body, redelivery.Redelivered, redelivery.DeliveryMode)
	}
	must(t, redelivery.Nack(false, true))
	unblock()
	firstRun.stop(t)

	// Open a fresh store connection and use a new adapter, as after a restart.
	restarted := engine.New(h.openStore(t), h.clock)
	fresh := h.observe(t, h.cfg, httpapi.NewBrokerHandler(restarted))
	if got := acceptedID(t, fresh.result(t)); got != operationID {
		t.Fatalf("replay operation ID = %q, want %q", got, operationID)
	}
	h.assertAcked(t, fresh)
	before, err := restarted.GetOperationByKey(h.ctx, key)
	must(t, err)
	if before.OperationID != operationID || before.Status != "PENDING" {
		t.Fatalf("operation after replay = %+v, want original pending %s", before, operationID)
	}
	h.runToIdle(t, restarted)
	after, err := restarted.GetOperationByKey(h.ctx, key)
	must(t, err)
	if after.OperationID != operationID {
		t.Fatalf("operation ID after apply = %q, want %q", after.OperationID, operationID)
	}
	assertPublication(t, after)
	h.count(t, &db.Operation{}, 1)
	h.count(t, &db.Definition{}, 1)
}

func invalidDeadLetters(t *testing.T, h *brokerHarness) {
	valid := h.observe(t, h.cfg, h.receiver)
	h.publish(t, deployEnvelope(t, "same-key", "original"))
	originalID := acceptedID(t, valid.result(t))
	h.assertAcked(t, valid)

	run := startConsumer(t, h.ctx, h.cfg, h.receiver)
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"malformed_json", []byte(`{"schemaVersion":1,"key":"malformed",`)},
		{"unknown_kind", envelope(t, "unknown", "NotACommand", map[string]any{})},
		{"key_conflict", deployEnvelope(t, "same-key", "different")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.publish(t, tc.body)
			got := h.take(t, h.cfg.DeadLetterQueue)
			if !bytes.Equal(got.Body, tc.body) || got.Exchange != h.cfg.DeadLetterExchange || got.DeliveryMode != amqp091.Persistent {
				t.Fatalf("dead letter: body=%q exchange=%q delivery mode=%d", got.Body, got.Exchange, got.DeliveryMode)
			}
			deaths, ok := got.Headers["x-death"].([]any)
			if !ok || len(deaths) != 1 {
				t.Fatalf("want one broker dead-letter event, headers = %+v", got.Headers)
			}
			death, ok := deaths[0].(amqp091.Table)
			if !ok || death["reason"] != "rejected" || death["queue"] != h.cfg.InputQueue {
				t.Fatalf("unexpected dead-letter event: %+v", deaths[0])
			}
			must(t, got.Ack(false))
		})
	}
	run.stop(t)
	h.assertEmpty(t)
	h.count(t, &db.Operation{}, 1)
	original, err := h.engine.GetOperationByKey(h.ctx, "same-key")
	must(t, err)
	if original.OperationID != originalID || original.Status != "PENDING" {
		t.Fatalf("reject changed the original operation: %+v", original)
	}
}

func transientRedelivery(t *testing.T, h *brokerHarness) {
	const key = "retry-db"
	body := deployEnvelope(t, key, "end")
	fault := &flakyAdmission{Store: h.store}
	fault.failures.Store(3)
	flaky := engine.New(fault, h.clock)
	receiver := httpapi.NewBrokerHandler(flaky)

	// Pull the first two deliveries ourselves, but settle through the adapter's
	// real delivery path, so Redelivered is broker evidence of a retry (no kill).
	h.publish(t, body)
	for i := 0; i < 2; i++ {
		delivery := h.take(t, h.cfg.InputQueue)
		if !bytes.Equal(delivery.Body, body) || delivery.Redelivered != (i != 0) {
			t.Fatalf("attempt %d: body=%q redelivered=%v", i+1, delivery.Body, delivery.Redelivered)
		}
		must(t, handleDelivery(h.ctx, receiver, delivery))
		h.count(t, &db.Operation{}, 0)
	}

	// Run must also requeue on a third store error, then settle the same message
	// when the fourth admission succeeds. There is only one publish of this body.
	observed := h.observe(t, h.cfg, receiver)
	if got := observed.result(t); got.Action != httpapi.Retry || got.OperationID != "" {
		t.Fatalf("store outage disposition = %+v, want retry", got)
	}
	operationID := acceptedID(t, observed.result(t))
	h.assertAcked(t, observed)
	pending, err := h.engine.GetOperationByKey(h.ctx, key)
	must(t, err)
	if pending.OperationID != operationID || pending.Status != "PENDING" {
		t.Fatalf("after recovery: operation = %+v, want pending %s", pending, operationID)
	}
	h.runToIdle(t, h.engine)
	h.count(t, &db.Operation{}, 1)
	h.count(t, &db.Definition{}, 1)
}

func lookupByKey(t *testing.T, h *brokerHarness) {
	const key = "deploy/v1?from=amqp+#%"
	observed := h.observe(t, h.cfg, h.receiver)
	h.publish(t, deployEnvelope(t, key, "end"))
	operationID := acceptedID(t, observed.result(t))
	h.assertAcked(t, observed)
	h.runToIdle(t, h.engine)

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/v1/operations/by-key/"+url.PathEscape(key), nil).WithContext(h.ctx)
	httpapi.NewHandler(h.engine).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("GET by key = HTTP %d: %s", response.Code, response.Body)
	}
	var operation application.Operation
	must(t, json.Unmarshal(response.Body.Bytes(), &operation))
	if operation.OperationID != operationID {
		t.Fatalf("HTTP operation ID = %q, want %q", operation.OperationID, operationID)
	}
	assertPublication(t, operation)
}

func reconnectAfterLoss(t *testing.T, h *brokerHarness) {
	cfg := h.cfg
	var disconnect func()
	cfg.URL, disconnect = consumerLink(t, h.cfg.URL)
	observed := h.observe(t, cfg, h.receiver)
	h.waitForConsumers(t, 1)
	disconnect()
	// No new Run is started: this message must be picked up after reconnecting.
	h.publish(t, deployEnvelope(t, "after-disconnect", "end"))
	acceptedID(t, observed.result(t))
	h.assertAcked(t, observed)
	h.count(t, &db.Operation{}, 1)
}

type flakyAdmission struct {
	store.Store
	failures atomic.Int32
}

func (s *flakyAdmission) Admit(ctx context.Context, admission store.Admission) (store.Operation, error) {
	if s.failures.Add(-1) >= 0 {
		return store.Operation{}, errors.New("test: database temporarily unavailable")
	}
	return s.Store.Admit(ctx, admission)
}

type brokerHarness struct {
	ctx                 context.Context
	cfg                 Config
	ch                  *amqp091.Channel
	backend, connection string
	database            *gorm.DB
	store               store.Store
	clock               *clock.Fake
	engine              *engine.Engine
	receiver            Receiver
}

func newBrokerHarness(t *testing.T, backend, dsn, brokerURL string) *brokerHarness {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	var nonce [8]byte
	_, err := rand.Read(nonce[:])
	must(t, err)
	name := fmt.Sprintf("workflow.l3.%x", nonce)
	h := &brokerHarness{ctx: ctx, backend: backend, clock: clock.NewFake(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)), cfg: Config{
		URL: brokerURL, InputQueue: name, DeadLetterExchange: name + ".dlx", DeadLetterQueue: name + ".dead",
		Prefetch: 1, ReconnectDelay: 25 * time.Millisecond,
	}}
	conn, err := amqp091.DialConfig(brokerURL, amqp091.Config{Dial: amqp091.DefaultDial(3 * time.Second)})
	must(t, err)
	t.Cleanup(func() { _ = conn.CloseDeadline(time.Now().Add(time.Second)) })
	// Use a fresh channel for each resource so a partial Declare failure can't
	// leave the other resources behind by closing our channel.
	t.Cleanup(func() {
		for _, queue := range []string{h.cfg.InputQueue, h.cfg.DeadLetterQueue} {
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
			err = ch.ExchangeDelete(h.cfg.DeadLetterExchange, false, false)
			_ = ch.Close()
		}
		if err != nil {
			t.Errorf("delete dead-letter exchange: %v", err)
		}
	})
	must(t, Declare(ctx, h.cfg))
	must(t, Declare(ctx, h.cfg))
	h.ch, err = conn.Channel()
	must(t, err)
	// Active redeclarations check equivalence (passive ones only check existence).
	_, err = h.ch.QueueDeclare(h.cfg.InputQueue, true, false, false, false,
		amqp091.Table{"x-dead-letter-exchange": h.cfg.DeadLetterExchange})
	must(t, err)
	_, err = h.ch.QueueDeclare(h.cfg.DeadLetterQueue, true, false, false, false, nil)
	must(t, err)
	must(t, h.ch.Confirm(false))

	if backend == "sqlite" {
		h.connection = filepath.Join(t.TempDir(), "workflow.db")
	} else {
		h.connection = testdb.PostgresSchema(t, dsn)
	}
	h.database = h.openDatabase(t)
	must(t, db.Migrate(ctx, h.database))
	h.store = db.NewRuntimeStore(h.database, func() int64 { return h.clock.Now().UnixMilli() })
	h.engine = engine.New(h.store, h.clock)
	h.receiver = httpapi.NewBrokerHandler(h.engine)
	return h
}

func (h *brokerHarness) openDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	database, err := db.Open(h.backend, h.connection)
	must(t, err)
	pool, err := database.DB()
	must(t, err)
	t.Cleanup(func() { must(t, pool.Close()) })
	return database
}

func (h *brokerHarness) openStore(t *testing.T) store.Store {
	t.Helper()
	return db.NewRuntimeStore(h.openDatabase(t), func() int64 { return h.clock.Now().UnixMilli() })
}

func (h *brokerHarness) count(t *testing.T, model any, want int64) {
	t.Helper()
	var count int64
	must(t, h.database.WithContext(h.ctx).Model(model).Count(&count).Error)
	if count != want {
		t.Fatalf("rows for %T = %d, want %d", model, count, want)
	}
}

func (h *brokerHarness) runToIdle(t *testing.T, e *engine.Engine) {
	t.Helper()
	runner, err := e.NewRunner("l3", time.Second)
	must(t, err)
	for i := 0; i < 20; i++ {
		didWork, err := runner.RunOnce(h.ctx)
		must(t, err)
		if !didWork {
			return
		}
	}
	t.Fatal("runner did not reach idle")
}

func (h *brokerHarness) publish(t *testing.T, body []byte) {
	t.Helper()
	confirmation, err := h.ch.PublishWithDeferredConfirmWithContext(h.ctx, "", h.cfg.InputQueue, true, false, amqp091.Publishing{
		ContentType: "application/json", DeliveryMode: amqp091.Persistent, Body: body,
	})
	must(t, err)
	ok, err := confirmation.WaitContext(h.ctx)
	must(t, err)
	if !ok {
		t.Fatal("broker did not confirm persistent publish")
	}
}

func (h *brokerHarness) take(t *testing.T, queue string) amqp091.Delivery {
	t.Helper()
	var delivery amqp091.Delivery
	poll(t, h.ctx, "delivery from "+queue, func() bool {
		got, ok, err := h.ch.Get(queue, false)
		must(t, err)
		delivery = got
		return ok
	})
	return delivery
}

func (h *brokerHarness) waitForConsumers(t *testing.T, want int) {
	t.Helper()
	poll(t, h.ctx, fmt.Sprintf("%d registered consumers", want), func() bool {
		queue, err := h.ch.QueueInspect(h.cfg.InputQueue)
		must(t, err)
		return queue.Consumers == want
	})
}

func (h *brokerHarness) assertEmpty(t *testing.T) {
	t.Helper()
	h.waitForConsumers(t, 0)
	for _, queue := range []string{h.cfg.InputQueue, h.cfg.DeadLetterQueue} {
		got, ok, err := h.ch.Get(queue, false)
		must(t, err)
		if ok {
			t.Fatalf("unexpected delivery left in %s: %q", queue, got.Body)
		}
	}
}

type runningConsumer struct {
	cancel context.CancelFunc
	done   chan error
	waited bool
}

func startConsumer(t *testing.T, ctx context.Context, cfg Config, receiver Receiver) *runningConsumer {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	run := &runningConsumer{cancel: cancel, done: make(chan error, 1)}
	go func() { run.done <- NewConsumer(cfg, receiver, slog.Default()).Run(ctx) }()
	t.Cleanup(func() { run.stop(t) })
	return run
}

func (r *runningConsumer) stop(t *testing.T) {
	t.Helper()
	if r.waited {
		return
	}
	r.waited = true
	r.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	must(t, await(t, ctx, r.done, "consumer to stop on cancellation"))
}

const barrierBody = "test settlement barrier (never admitted)"

type observedConsumer struct {
	*runningConsumer
	ctx      context.Context
	received <-chan httpapi.DeliveryResult
	barrier  <-chan struct{}
}

func (h *brokerHarness) observe(t *testing.T, cfg Config, receiver Receiver) *observedConsumer {
	t.Helper()
	received := make(chan httpapi.DeliveryResult, 16)
	barrier := make(chan struct{}, 1)
	run := startConsumer(t, h.ctx, cfg, receiveFunc(func(ctx context.Context, body []byte) httpapi.DeliveryResult {
		if string(body) == barrierBody {
			select {
			case barrier <- struct{}{}:
			case <-ctx.Done():
			}
			<-ctx.Done()
			return httpapi.DeliveryResult{Action: httpapi.Retry}
		}
		result := receiver.Receive(ctx, body)
		select {
		case received <- result:
		case <-ctx.Done():
		}
		return result
	}))
	return &observedConsumer{runningConsumer: run, ctx: h.ctx, received: received, barrier: barrier}
}

func (o *observedConsumer) result(t *testing.T) httpapi.DeliveryResult {
	t.Helper()
	return await(t, o.ctx, o.received, "consumer's admission decision")
}

func (h *brokerHarness) assertAcked(t *testing.T, observed *observedConsumer) {
	t.Helper()
	// Prefetch=1: this delivery cannot reach the callback before the previous
	// one is settled. Cancel with the barrier outstanding, then verify every
	// real command is gone (not merely unacked or dead-lettered).
	h.publish(t, []byte(barrierBody))
	await(t, h.ctx, observed.barrier, "settlement barrier")
	observed.stop(t)
	got := h.take(t, h.cfg.InputQueue)
	if string(got.Body) != barrierBody || !got.Redelivered {
		t.Fatalf("after cancellation: got body %q, redelivered=%v; want only the barrier redelivered", got.Body, got.Redelivered)
	}
	must(t, got.Ack(false))
	h.assertEmpty(t)
	select {
	case unexpected := <-observed.received:
		t.Fatalf("unexpected extra admission result: %+v", unexpected)
	default:
	}
}

func await[T any](t *testing.T, ctx context.Context, ch <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-ctx.Done():
		t.Fatalf("waiting for %s: %v", what, ctx.Err())
		var zero T
		return zero
	}
}

func poll(t *testing.T, ctx context.Context, what string, ready func() bool) {
	t.Helper()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		await(t, ctx, ticker.C, what)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func acceptedID(t *testing.T, result httpapi.DeliveryResult) string {
	t.Helper()
	if result.Action != httpapi.Ack || result.OperationID == "" {
		t.Fatalf("admission decision = %+v, want ack with operation ID", result)
	}
	return result.OperationID
}

func assertPublication(t *testing.T, operation application.Operation) {
	t.Helper()
	if operation.Status != "SUCCEEDED" || operation.Error != nil || len(operation.Result) == 0 {
		t.Fatalf("operation did not succeed: %+v", operation)
	}
	var result struct {
		ProcessKey string `json:"processKey"`
		Version    int    `json:"version"`
	}
	must(t, json.Unmarshal(operation.Result, &result))
	if result.ProcessKey != "l3" || result.Version != 1 {
		t.Fatalf("publication result = %s, want l3 version 1", operation.Result)
	}
}

func envelope(t *testing.T, key, kind string, payload any) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"schemaVersion": 1, "key": key, "kind": kind, "target": map[string]any{}, "payload": payload,
	})
	must(t, err)
	return body
}

func deployEnvelope(t *testing.T, key, endID string) []byte {
	t.Helper()
	model := fmt.Sprintf(`<definitions xmlns="http://www.omg.org/spec/BPMN/20100524/MODEL">
	  <process id="l3" isExecutable="true">
	    <startEvent id="start"/><endEvent id="%[1]s"/>
	    <sequenceFlow id="flow" sourceRef="start" targetRef="%[1]s"/>
	  </process>
	</definitions>`, endID)
	return envelope(t, key, "Deploy", map[string]any{"files": []map[string]string{{"name": "l3.bpmn", "content": model}}})
}
