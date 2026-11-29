// Package amqp is the AMQP 0-9-1 transport for the broker adapter contract.
// It consumes command envelopes from a durable input queue with manual
// settlement and hands each body to the inbox port (httpapi.Handler.Receive).
package amqp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"
	"github.com/ssge/workflow/internal/httpapi"
)

const (
	// DefaultPrefetch is the number of unacknowledged deliveries (and
	// concurrent admissions) per consumer when Config.Prefetch is not positive.
	DefaultPrefetch = 8
	// DefaultReconnectDelay applies when Config.ReconnectDelay is not positive.
	DefaultReconnectDelay = time.Second

	defaultDialTimeout = 30 * time.Second
	closeTimeout       = 5 * time.Second
)

// Config names the broker and its topology. The input queue dead-letters
// rejected deliveries to DeadLetterExchange, which routes them to
// DeadLetterQueue.
type Config struct {
	URL                string
	InputQueue         string
	DeadLetterExchange string
	DeadLetterQueue    string
	// Prefetch bounds unacknowledged deliveries and concurrent admissions.
	Prefetch int
	// ReconnectDelay is the pause before reconnecting after a transport loss
	// and before requeueing a delivery whose admission must be retried.
	ReconnectDelay time.Duration
}

// Receiver is the broker adapter port; *httpapi.Handler implements it.
type Receiver interface {
	Receive(context.Context, []byte) httpapi.DeliveryResult
}

func (cfg Config) validate() error {
	switch {
	case cfg.URL == "":
		return errors.New("AMQP URL is required")
	case cfg.InputQueue == "":
		return errors.New("AMQP input queue name is required")
	case cfg.DeadLetterExchange == "":
		return errors.New("AMQP dead-letter exchange name is required")
	case cfg.DeadLetterQueue == "":
		return errors.New("AMQP dead-letter queue name is required")
	case cfg.InputQueue == cfg.DeadLetterQueue:
		return errors.New("AMQP input and dead-letter queues must differ")
	}
	return nil
}

func (cfg Config) withDefaults() Config {
	if cfg.Prefetch <= 0 {
		cfg.Prefetch = DefaultPrefetch
	}
	if cfg.ReconnectDelay <= 0 {
		cfg.ReconnectDelay = DefaultReconnectDelay
	}
	return cfg
}

// Declare idempotently creates the durable dead-letter exchange and queue and
// the durable input queue that dead-letters to them.
func Declare(ctx context.Context, cfg Config) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	conn, err := dial(ctx, cfg.URL)
	if err != nil {
		return fmt.Errorf("connect to AMQP broker: %w", err)
	}
	defer conn.CloseDeadline(time.Now().Add(closeTimeout))
	stop := context.AfterFunc(ctx, func() { _ = conn.CloseDeadline(time.Now()) })
	defer stop()
	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("open AMQP channel: %w", err)
	}
	if err := declare(ch, cfg); err != nil {
		return err
	}
	if err := ch.Close(); err != nil {
		return fmt.Errorf("close AMQP channel: %w", err)
	}
	return ctx.Err()
}

func declare(ch *amqp091.Channel, cfg Config) error {
	if err := ch.ExchangeDeclare(cfg.DeadLetterExchange, amqp091.ExchangeFanout, true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare dead-letter exchange %q: %w", cfg.DeadLetterExchange, err)
	}
	if _, err := ch.QueueDeclare(cfg.DeadLetterQueue, true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare dead-letter queue %q: %w", cfg.DeadLetterQueue, err)
	}
	if err := ch.QueueBind(cfg.DeadLetterQueue, "", cfg.DeadLetterExchange, false, nil); err != nil {
		return fmt.Errorf("bind dead-letter queue %q: %w", cfg.DeadLetterQueue, err)
	}
	if _, err := ch.QueueDeclare(cfg.InputQueue, true, false, false, false,
		amqp091.Table{"x-dead-letter-exchange": cfg.DeadLetterExchange}); err != nil {
		return fmt.Errorf("declare input queue %q: %w", cfg.InputQueue, err)
	}
	return nil
}

// dial connects like amqp091.DialConfig, but cancellation of ctx aborts the
// TCP connect and the AMQP handshake.
func dial(ctx context.Context, url string) (*amqp091.Connection, error) {
	uri, err := amqp091.ParseURI(url)
	if err != nil {
		return nil, err
	}
	timeout := defaultDialTimeout
	if uri.ConnectionTimeout > 0 {
		timeout = time.Duration(uri.ConnectionTimeout) * time.Millisecond
	}
	var mu sync.Mutex
	var socket net.Conn
	stop := context.AfterFunc(ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		if socket != nil {
			_ = socket.Close()
		}
	})
	defer stop()
	properties := amqp091.NewConnectionProperties()
	properties.SetClientConnectionName("workflow-engine")
	conn, err := amqp091.DialConfig(url, amqp091.Config{
		Properties: properties,
		Dial: func(network, address string) (net.Conn, error) {
			c, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			// Bound the handshake; amqp091 clears the deadline once connected.
			if err := c.SetDeadline(time.Now().Add(timeout)); err != nil {
				_ = c.Close()
				return nil, err
			}
			mu.Lock()
			defer mu.Unlock()
			if ctx.Err() != nil {
				_ = c.Close()
				return nil, ctx.Err()
			}
			socket = c
			return c, nil
		},
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if !stop() && ctx.Err() != nil {
		_ = conn.CloseDeadline(time.Now())
		return nil, ctx.Err()
	}
	return conn, nil
}

// Consumer feeds deliveries from the input queue to a Receiver and settles
// each one according to the receiver's decision.
type Consumer struct {
	cfg      Config
	receiver Receiver
	logger   *slog.Logger
}

func NewConsumer(cfg Config, receiver Receiver, logger *slog.Logger) *Consumer {
	if logger == nil {
		logger = slog.Default()
	}
	return &Consumer{cfg: cfg.withDefaults(), receiver: receiver, logger: logger}
}

// Run consumes until ctx is cancelled, reconnecting (and redeclaring the
// topology) after every connection or channel loss. It returns nil on
// cancellation and an error only for an invalid configuration.
func (c *Consumer) Run(ctx context.Context) error {
	if err := c.cfg.validate(); err != nil {
		return err
	}
	for {
		err := c.session(ctx)
		if ctx.Err() != nil {
			return nil
		}
		c.logger.Warn("AMQP consumer disconnected; reconnecting",
			"queue", c.cfg.InputQueue, "error", err, "delay", c.cfg.ReconnectDelay)
		if !sleep(ctx, c.cfg.ReconnectDelay) {
			return nil
		}
	}
}

// session runs one connection until it is lost or ctx is cancelled. It waits
// for in-flight deliveries to finish before closing the connection, so that
// unsettled deliveries are requeued by the broker.
func (c *Consumer) session(ctx context.Context) error {
	conn, err := dial(ctx, c.cfg.URL)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.CloseDeadline(time.Now().Add(closeTimeout))
	connClosed := conn.NotifyClose(make(chan *amqp091.Error, 1))
	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("open channel: %w", err)
	}
	chClosed := ch.NotifyClose(make(chan *amqp091.Error, 1))
	cancelled := ch.NotifyCancel(make(chan string, 1))
	if err := declare(ch, c.cfg); err != nil {
		return err
	}
	if err := ch.Qos(c.cfg.Prefetch, 0, false); err != nil {
		return fmt.Errorf("set prefetch: %w", err)
	}
	deliveries, err := ch.Consume(c.cfg.InputQueue, "", false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("consume %q: %w", c.cfg.InputQueue, err)
	}
	c.logger.Info("AMQP consumer subscribed", "queue", c.cfg.InputQueue, "prefetch", c.cfg.Prefetch)

	workCtx, stopWork := context.WithCancel(ctx)
	defer stopWork()
	receiver := &loggingReceiver{inner: c.receiver, logger: c.logger, retryDelay: c.cfg.ReconnectDelay}
	var workers sync.WaitGroup
	for i := 0; i < c.cfg.Prefetch; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			c.work(workCtx, receiver, deliveries)
		}()
	}

	var result error
	select {
	case <-ctx.Done():
	case err := <-connClosed:
		result = closeError("connection", err)
	case err := <-chClosed:
		result = closeError("channel", err)
	case tag := <-cancelled:
		result = fmt.Errorf("broker cancelled consumer %q", tag)
	}
	stopWork()
	workers.Wait()
	return result
}

func closeError(what string, err *amqp091.Error) error {
	if err == nil {
		return fmt.Errorf("AMQP %s closed", what)
	}
	return fmt.Errorf("AMQP %s closed: %w", what, err)
}

func (c *Consumer) work(ctx context.Context, receiver Receiver, deliveries <-chan amqp091.Delivery) {
	for {
		var delivery amqp091.Delivery
		select {
		case <-ctx.Done():
			return
		case d, ok := <-deliveries:
			if !ok {
				return
			}
			delivery = d
		}
		// An unsettled delivery is requeued when the channel closes.
		if ctx.Err() != nil {
			return
		}
		if err := handleDelivery(ctx, receiver, delivery); err != nil {
			if ctx.Err() != nil {
				c.logger.Debug("AMQP delivery left for redelivery", "tag", delivery.DeliveryTag, "error", err)
				return
			}
			c.logger.Error("AMQP delivery not settled by a decision", "tag", delivery.DeliveryTag, "error", err)
			if !sleep(ctx, c.cfg.ReconnectDelay) {
				return
			}
		}
	}
}

// handleDelivery passes one delivery to the receiver and settles it: ack only
// for a live ack decision with an operation ID, reject without requeue (so the
// broker dead-letters it) for a permanent rejection, and requeue otherwise.
// Cancellation, a panic or a missing decision never acknowledges.
func handleDelivery(ctx context.Context, receiver Receiver, delivery amqp091.Delivery) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = errors.Join(fmt.Errorf("receiver panicked: %v", recovered), requeue(delivery))
		}
	}()
	result := receiver.Receive(ctx, delivery.Body)
	if cause := ctx.Err(); cause != nil {
		return errors.Join(fmt.Errorf("delivery cancelled before settlement: %w", cause), requeue(delivery))
	}
	switch result.Action {
	case httpapi.Ack:
		if result.OperationID != "" {
			if err := delivery.Ack(false); err != nil {
				return fmt.Errorf("ack delivery: %w", err)
			}
			return nil
		}
	case httpapi.Retry:
		return requeue(delivery)
	case httpapi.Reject:
		if err := delivery.Reject(false); err != nil {
			return fmt.Errorf("reject delivery: %w", err)
		}
		return nil
	}
	return errors.Join(fmt.Errorf("receiver returned no valid decision: %+v", result), requeue(delivery))
}

func requeue(delivery amqp091.Delivery) error {
	if err := delivery.Nack(false, true); err != nil {
		return fmt.Errorf("requeue delivery: %w", err)
	}
	return nil
}

// loggingReceiver logs non-ack decisions and delays a retry decision so a
// store outage does not turn into a hot redelivery loop.
type loggingReceiver struct {
	inner      Receiver
	logger     *slog.Logger
	retryDelay time.Duration
}

func (r *loggingReceiver) Receive(ctx context.Context, body []byte) httpapi.DeliveryResult {
	result := r.inner.Receive(ctx, body)
	switch result.Action {
	case httpapi.Reject:
		r.logger.Warn("AMQP delivery rejected to dead-letter queue", "code", result.Code)
	case httpapi.Retry:
		if ctx.Err() == nil {
			r.logger.Warn("AMQP delivery admission failed; requeueing", "delay", r.retryDelay)
			sleep(ctx, r.retryDelay)
		}
	}
	return result
}

func sleep(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
