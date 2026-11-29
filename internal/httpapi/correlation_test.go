package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"testing"
)

func TestCorrelationHTTP(t *testing.T) {
	const (
		path = "/v1/messages"
		key  = "producer/42"
		body = `{"messageName":"Order delivered","correlationKey":"order-42","variables":{"shipment":{"carrier":"rail"},"note":null}}`
	)
	envelope := func(targetMember, payload string) []byte {
		return fmt.Appendf(nil, `{"schemaVersion":1,"key":%q,"kind":"Correlate",%s"payload":%s}`, key, targetMember, payload)
	}

	t.Run("L4_http_receipt_and_broker_parity", func(t *testing.T) {
		for _, payload := range []string{body, `{"messageName":"Order delivered","correlationKey":"order-42","variables":{}}`} {
			service := &fakeService{}
			response := serveRepair(NewHandler(service), http.MethodPost, path, key, payload)
			if response.Code != http.StatusAccepted || response.Header().Get("Location") != "/v1/operations/op-7" {
				t.Fatalf("response = %d %s, Location = %q", response.Code, response.Body, response.Header().Get("Location"))
			}
			requireRepairJSON(t, response.Body.Bytes(), `{"operationId":"op-7","status":"PENDING"}`)
			checkAccepted := func() {
				t.Helper()
				cmd := service.command
				if service.key != key || string(cmd.Kind) != "Correlate" || len(cmd.Target) != 0 {
					t.Fatalf("admitted key=%q command=%+v", service.key, cmd)
				}
				requireRepairJSON(t, cmd.Payload, payload)
			}
			checkAccepted()

			*service = fakeService{}
			got := NewBrokerHandler(service).Receive(context.Background(), envelope(`"target":{},`, payload))
			if got != (DeliveryResult{Action: Ack, OperationID: "op-7"}) {
				t.Fatalf("delivery = %+v, want acknowledgement of op-7", got)
			}
			checkAccepted()
		}
	})

	t.Run("L4_http_requires_idempotency_key", func(t *testing.T) {
		for _, invalid := range []string{"", "has space"} {
			service := &fakeService{}
			response := serveRepair(NewHandler(service), http.MethodPost, path, invalid, body)
			requireRepairHTTPError(t, response, http.StatusBadRequest, "INVALID_REQUEST")
			if service.command.Kind != "" {
				t.Fatalf("invalid key %q reached admission as %+v", invalid, service.command)
			}
		}
	})

	// Unlike Start, the R2b request does not mark variables optional. A producer
	// with no writes sends an empty object, not null or an omitted field.
	for _, tc := range []struct{ name, payload string }{
		{"unknown_field", `{"messageName":"order","correlationKey":"42","variables":{},"instanceId":"i"}`},
		{"missing_name", `{"correlationKey":"42","variables":{}}`},
		{"empty_name", `{"messageName":"","correlationKey":"42","variables":{}}`},
		{"non_string_name", `{"messageName":false,"correlationKey":"42","variables":{}}`},
		{"missing_key", `{"messageName":"order","variables":{}}`},
		{"empty_key", `{"messageName":"order","correlationKey":"","variables":{}}`},
		{"non_string_key", `{"messageName":"order","correlationKey":42,"variables":{}}`},
		{"missing_variables", `{"messageName":"order","correlationKey":"42"}`},
		{"null_variables", `{"messageName":"order","correlationKey":"42","variables":null}`},
		{"array_variables", `{"messageName":"order","correlationKey":"42","variables":[]}`},
		{"scalar_variables", `{"messageName":"order","correlationKey":"42","variables":true}`},
		{"duplicate_variable", `{"messageName":"order","correlationKey":"42","variables":{"x":1,"x":2}}`},
	} {
		t.Run("L4_reject_"+tc.name, func(t *testing.T) {
			service := &fakeService{}
			response := serveRepair(NewHandler(service), http.MethodPost, path, key, tc.payload)
			requireRepairHTTPError(t, response, http.StatusBadRequest, "INVALID_REQUEST")
			got := NewBrokerHandler(service).Receive(context.Background(), envelope(`"target":{},`, tc.payload))
			if got != (DeliveryResult{Action: Reject, Code: "INVALID_ENVELOPE"}) || service.command.Kind != "" {
				t.Fatalf("invalid payload reached admission: delivery=%+v command=%+v", got, service.command)
			}
		})
	}

	t.Run("L4_broker_target_must_be_empty_object", func(t *testing.T) {
		for _, target := range []string{``, `"target":null,`, `"target":[],`, `"target":{"instanceId":"i"},`, `"target":{"correlationKey":"order-42"},`} {
			service := &fakeService{}
			got := NewBrokerHandler(service).Receive(context.Background(), envelope(target, body))
			if got != (DeliveryResult{Action: Reject, Code: "INVALID_ENVELOPE"}) || service.command.Kind != "" {
				t.Fatalf("invalid target %q: delivery=%+v command=%+v", target, got, service.command)
			}
		}
	})
}
