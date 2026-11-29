package amqp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"
	"github.com/ssge/workflow/db"
	"github.com/ssge/workflow/internal/application"
	"github.com/ssge/workflow/internal/engine"
	"github.com/ssge/workflow/internal/httpapi"
)

func TestBrokerL4(t *testing.T) {
	brokerURL := os.Getenv("WORKFLOW_TEST_AMQP_URL")
	if brokerURL == "" {
		t.Skip("set WORKFLOW_TEST_AMQP_URL to run real AMQP L4 contracts")
	}
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			dsn := os.Getenv("WORKFLOW_TEST_POSTGRES_DSN")
			if backend == "postgres" && dsn == "" {
				t.Skip("set WORKFLOW_TEST_POSTGRES_DSN to run PostgreSQL L4 contracts")
			}
			t.Run("L4_http_then_amqp_redelivery_single_resume", func(t *testing.T) {
				testCorrelationRedelivery(t, newBrokerHarness(t, backend, dsn, brokerURL))
			})
		})
	}
}

func testCorrelationRedelivery(t *testing.T, h *brokerHarness) {
	const key = "deliver/order-42"
	const payload = `{"messageName":"Order delivered","correlationKey":"order-42","variables":{"count":7,"delivery":{"carrier":"rail"},"note":null}}`
	handler := httpapi.NewHandler(h.engine)
	post := func(path, key, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(h.ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	admit := func(path, key, body string) string {
		t.Helper()
		response := post(path, key, body)
		var r application.Receipt
		if err := json.Unmarshal(response.Body.Bytes(), &r); err != nil || response.Code != http.StatusAccepted || r.OperationID == "" ||
			r.Status != "PENDING" || response.Header().Get("Location") != "/v1/operations/"+r.OperationID {
			t.Fatalf("POST %s = %d %s Location=%q: %v", path, response.Code, response.Body, response.Header().Get("Location"), err)
		}
		return r.OperationID
	}
	get := func(path string, value any) {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil).WithContext(h.ctx))
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, response.Code, response.Body)
		}
		must(t, json.Unmarshal(response.Body.Bytes(), value))
	}
	getSuccess := func(id string) application.Operation {
		t.Helper()
		var op application.Operation
		get("/v1/operations/"+url.PathEscape(id), &op)
		if op.OperationID != id || op.Status != "SUCCEEDED" || op.Error != nil || len(op.Result) == 0 {
			t.Fatalf("operation %q did not succeed: status=%q result=%s error=%+v", id, op.Status, op.Result, op.Error)
		}
		return op
	}

	bpmn, err := os.ReadFile("../../testdata/correlation/wait.bpmn")
	must(t, err)
	deploy, err := json.Marshal(map[string]any{"files": []map[string]string{{"name": "wait.bpmn", "content": string(bpmn)}}})
	must(t, err)
	published := admit("/v1/deployments", "publish", string(deploy))
	h.runToIdle(t, h.engine)
	getSuccess(published)
	started := admit("/v1/instances", "start", `{"processKey":"correlation","variables":{"orderId":"42","count":0,"preserved":"original","note":"old"}}`)
	h.runToIdle(t, h.engine)
	var created struct {
		InstanceID string `json:"instanceId"`
	}
	must(t, json.Unmarshal(getSuccess(started).Result, &created))
	if created.InstanceID == "" {
		t.Fatal("start returned no instance ID")
	}
	instancePath := "/v1/instances/" + url.PathEscape(created.InstanceID)
	var wait application.Instance
	get(instancePath, &wait)
	if wait.InstanceID != created.InstanceID || wait.Status != "RUNNING" || wait.Incident != nil || wait.EndedAt != nil {
		t.Fatalf("GET while parked at the message catch = %+v", wait)
	}
	var before application.Page[application.JournalEntry]
	get(instancePath+"/history", &before)
	if len(before.Items) == 0 || int64(len(before.Items)) != wait.Revision || before.NextCursor != nil {
		t.Fatalf("incomplete journal at the wait: %+v", before)
	}

	id := admit("/v1/messages", key, payload)
	runner, err := h.engine.NewRunner("l4-http", time.Second)
	must(t, err)
	worked, err := runner.RunOnce(h.ctx)
	must(t, err)
	if !worked {
		t.Fatal("Correlate was admitted without runnable work")
	}
	op := getSuccess(id)
	var result struct {
		InstanceID string `json:"instanceId"`
		Revision   int64  `json:"revision"`
	}
	must(t, json.Unmarshal(op.Result, &result))
	if result.InstanceID != wait.InstanceID || result.Revision != wait.Revision+1 {
		t.Fatalf("unexpected Correlate result: %s", op.Result)
	}
	wantMerged := `{"orderId":"42","count":7,"preserved":"original","delivery":{"carrier":"rail"},"note":null}`
	var merged application.Instance
	get(instancePath, &merged)
	if merged.Revision != result.Revision || merged.Status != "RUNNING" {
		t.Fatalf("merge and resume were not committed in a single transition: %+v", merged)
	}
	checkCorrelationVariables(t, merged, wantMerged)

	// Use a fresh store connection for AMQP, so only durable inbox state can
	// recognize the HTTP command. No runner runs during broker settlement.
	receiver := httpapi.NewBrokerHandler(engine.New(h.openStore(t), h.clock))
	body := envelope(t, key, "Correlate", json.RawMessage(payload))
	observed := h.observe(t, h.cfg, receiver)
	h.publish(t, body)
	if got := acceptedID(t, observed.result(t)); got != id {
		t.Fatalf("AMQP replay operation = %q, want HTTP operation %q", got, id)
	}
	h.assertAcked(t, observed)

	// Requeue a second delivery of the identical envelope and verify that the
	// actual RabbitMQ redelivery is also acknowledged by the adapter.
	h.publish(t, body)
	first := h.take(t, h.cfg.InputQueue)
	if first.Redelivered || !bytes.Equal(first.Body, body) {
		t.Fatalf("unexpected second publish: redelivered=%v body=%q", first.Redelivered, first.Body)
	}
	must(t, first.Nack(false, true))
	redelivery := h.take(t, h.cfg.InputQueue)
	if !redelivery.Redelivered || !bytes.Equal(redelivery.Body, body) || redelivery.DeliveryMode != amqp091.Persistent {
		t.Fatalf("unexpected broker redelivery: redelivered=%v body=%q mode=%d", redelivery.Redelivered, redelivery.Body, redelivery.DeliveryMode)
	}
	var decision httpapi.DeliveryResult
	must(t, handleDelivery(h.ctx, receiveFunc(func(ctx context.Context, body []byte) httpapi.DeliveryResult {
		decision = receiver.Receive(ctx, body)
		return decision
	}), redelivery))
	if got := acceptedID(t, decision); got != id {
		t.Fatalf("RabbitMQ redelivery operation = %q, want HTTP operation %q", got, id)
	}
	h.assertEmpty(t)

	conflict := post("/v1/messages", key, strings.Replace(payload, `"count":7`, `"count":8`, 1))
	var errorBody struct {
		Error application.Failure `json:"error"`
	}
	must(t, json.Unmarshal(conflict.Body.Bytes(), &errorBody))
	if conflict.Code != http.StatusConflict || errorBody.Error.Code != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("changed body under the same key = %d %s, want IDEMPOTENCY_CONFLICT", conflict.Code, conflict.Body)
	}

	var stillMerged application.Instance
	get(instancePath, &stillMerged)
	if stillMerged.Revision != merged.Revision || stillMerged.Status != "RUNNING" {
		t.Fatalf("redelivery advanced the instance: %+v", stillMerged)
	}
	checkCorrelationVariables(t, stillMerged, wantMerged)
	var byKey application.Operation
	get("/v1/operations/by-key/"+url.PathEscape(key), &byKey)
	if !reflect.DeepEqual(byKey, op) {
		t.Fatalf("redelivery changed the HTTP operation: before=%+v after=%+v", op, byKey)
	}
	h.count(t, &db.Operation{}, 3)

	h.runToIdle(t, h.engine)
	var end application.Instance
	get(instancePath, &end)
	if end.Status != "COMPLETED" || end.Revision != wait.Revision+3 {
		t.Fatalf("after draining, want one resume, one script and completion: %+v", end)
	}
	checkCorrelationVariables(t, end, `{"orderId":"42","count":8,"preserved":"original","delivery":{"carrier":"rail"},"note":null}`)
	var history application.Page[application.JournalEntry]
	get(instancePath+"/history", &history)
	if len(history.Items) != len(before.Items)+3 || history.NextCursor != nil || !reflect.DeepEqual(before.Items, history.Items[:len(before.Items)]) {
		t.Fatalf("unexpected journal before/after resume: before=%+v after=%+v", before, history)
	}
	for i, kind := range []string{"STEP", "STEP", "COMPLETED"} {
		entry := history.Items[len(before.Items)+i]
		if entry.InstanceID != wait.InstanceID || entry.Revision != wait.Revision+int64(i)+1 || entry.Kind != kind {
			t.Fatalf("history entry = %+v, want %s at the next revision", entry, kind)
		}
	}
}

func checkCorrelationVariables(t *testing.T, in application.Instance, expected string) {
	t.Helper()
	var got, want map[string]any
	must(t, json.Unmarshal(in.Variables, &got))
	must(t, json.Unmarshal([]byte(expected), &want))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("instance variables = %s, want %s", in.Variables, expected)
	}
}
