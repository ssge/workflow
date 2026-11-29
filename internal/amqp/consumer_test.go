// Work package 2C test/implementation contract (github.com/ssge/workflow/internal/amqp):
//
//	type Config struct {
//	    URL, InputQueue, DeadLetterExchange, DeadLetterQueue string
//	    Prefetch int
//	    ReconnectDelay time.Duration
//	}
//	type Receiver interface {
//	    Receive(context.Context, []byte) httpapi.DeliveryResult
//	}
//	func Declare(ctx context.Context, cfg Config) error
//	func NewConsumer(cfg Config, receiver Receiver, logger *slog.Logger) *Consumer
//	func (*Consumer) Run(ctx context.Context) error
//	func handleDelivery(ctx context.Context, receiver Receiver, delivery amqp091.Delivery) error
//
// handleDelivery is the package-private, one-delivery seam used by Run. Both
// queues are durable/non-exclusive/non-auto-delete; the input queue uses
// x-dead-letter-exchange without a routing-key override. The durable DLX routes
// rejects to the configured dead-letter queue. Declare is idempotent. Run
// consumes with manual settlement, honors prefetch, reconnects after transport
// loss, and returns nil on cancellation. Cancellation or panic before a
// decision must not turn into an acknowledgement.
//
// httpapi.NewBrokerHandler(service application.Service) *httpapi.Handler
// exposes the existing Receive port without changing NewHandler's HTTP API.
// cmd/workflow's config has an amqp field of type amqp.Config. configFromEnv
// reads WORKFLOW_AMQP_URL (empty disables AMQP), WORKFLOW_AMQP_INPUT_QUEUE
// (workflow.commands), WORKFLOW_AMQP_DEAD_LETTER_EXCHANGE (workflow.commands.dlx),
// and WORKFLOW_AMQP_DEAD_LETTER_QUEUE (workflow.commands.dead). Enabled serve
// must declare topology successfully before serving HTTP; it fails startup if
// the configured broker is unreachable.
package amqp

import (
	"context"
	"slices"
	"testing"

	amqp091 "github.com/rabbitmq/amqp091-go"
	"github.com/ssge/workflow/internal/httpapi"
)

var _ Receiver = (*httpapi.Handler)(nil)

type receiveFunc func(context.Context, []byte) httpapi.DeliveryResult

func (f receiveFunc) Receive(ctx context.Context, body []byte) httpapi.DeliveryResult {
	return f(ctx, body)
}

type settlement struct {
	method            string
	tag               uint64
	multiple, requeue bool
}

type recordedSettlements []settlement

func (r *recordedSettlements) Ack(tag uint64, multiple bool) error {
	*r = append(*r, settlement{method: "ack", tag: tag, multiple: multiple})
	return nil
}

func (r *recordedSettlements) Nack(tag uint64, multiple, requeue bool) error {
	*r = append(*r, settlement{method: "nack", tag: tag, multiple: multiple, requeue: requeue})
	return nil
}

func (r *recordedSettlements) Reject(tag uint64, requeue bool) error {
	*r = append(*r, settlement{method: "reject", tag: tag, requeue: requeue})
	return nil
}

func TestDeliveryDisposition(t *testing.T) {
	const tag = 42
	for _, tc := range []struct {
		name   string
		result httpapi.DeliveryResult
		want   []settlement
	}{
		{"ack_only_after_admission", httpapi.DeliveryResult{Action: httpapi.Ack, OperationID: "op-7"}, []settlement{{method: "ack", tag: tag}}},
		{"retry_requeues", httpapi.DeliveryResult{Action: httpapi.Retry}, []settlement{{method: "nack", tag: tag, requeue: true}}},
		{"reject_does_not_requeue", httpapi.DeliveryResult{Action: httpapi.Reject, Code: "INVALID_ENVELOPE"}, []settlement{{method: "reject", tag: tag}, {method: "nack", tag: tag}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls recordedSettlements
			received := 0
			receiver := receiveFunc(func(_ context.Context, body []byte) httpapi.DeliveryResult {
				received++
				if string(body) != "original body" || len(calls) != 0 {
					t.Fatalf("before decision: body = %q, settlements = %+v", body, calls)
				}
				return tc.result
			})
			if err := handleDelivery(context.Background(), receiver, amqp091.Delivery{
				Acknowledger: &calls, DeliveryTag: tag, Body: []byte("original body"),
			}); err != nil {
				t.Fatal(err)
			}
			if received != 1 || len(calls) != 1 || !slices.Contains(tc.want, calls[0]) {
				t.Fatalf("Receive called %d times, settlements = %+v; want one call and one of %+v", received, calls, tc.want)
			}
		})
	}
}

func TestDeliveryWithoutDecisionNeverAcks(t *testing.T) {
	for _, name := range []string{"panic", "cancelled_before_result", "empty_result"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var calls recordedSettlements
			called := false
			receiver := receiveFunc(func(context.Context, []byte) httpapi.DeliveryResult {
				called = true
				switch name {
				case "panic":
					panic("receiver crashed before returning")
				case "cancelled_before_result":
					cancel()
					return httpapi.DeliveryResult{Action: httpapi.Ack, OperationID: "op-7"}
				default:
					return httpapi.DeliveryResult{}
				}
			})
			defer func() {
				if recovered := recover(); recovered != nil && recovered != "receiver crashed before returning" {
					panic(recovered)
				}
				if !called {
					t.Fatal("receiver never reached the tested failure point")
				}
				for _, call := range calls {
					if call.method == "ack" {
						t.Fatalf("acknowledged without a live decision: %+v", calls)
					}
				}
			}()
			_ = handleDelivery(ctx, receiver, amqp091.Delivery{Acknowledger: &calls, DeliveryTag: 42, Body: []byte("original body")})
		})
	}
}
