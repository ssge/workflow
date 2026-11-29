package amqp

import (
	"context"
	"io"
	"net"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"
)

// A TCP fault affects only the adapter, leaving the publisher and observers
// connected to the real broker. The proxy also forwards TLS without inspecting it.
func consumerLink(t *testing.T, brokerURL string) (proxiedURL string, disconnect func()) {
	t.Helper()
	uri, err := amqp091.ParseURI(brokerURL)
	if err != nil {
		t.Fatalf("parse broker URL: %v", err)
	}
	target := net.JoinHostPort(uri.Host, strconv.Itoa(uri.Port))
	u, err := url.Parse(brokerURL)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u.Host = listener.Addr().String()
	if uri.Scheme == "amqps" && uri.ServerName == "" {
		query := u.Query()
		query.Set("server_name_indication", uri.Host)
		u.RawQuery = query.Encode()
	}

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	var mu sync.Mutex
	active := make(map[net.Conn]net.Conn)
	disconnect = func() {
		mu.Lock()
		defer mu.Unlock()
		for client, broker := range active {
			_ = client.Close()
			_ = broker.Close()
		}
	}
	t.Cleanup(func() {
		cancel()
		_ = listener.Close()
		disconnect()
		wg.Wait()
	})

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer client.Close()
				broker, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", target)
				if err != nil {
					return
				}
				defer broker.Close()
				mu.Lock()
				if ctx.Err() != nil {
					mu.Unlock()
					return
				}
				active[client] = broker
				mu.Unlock()
				defer func() {
					mu.Lock()
					delete(active, client)
					mu.Unlock()
				}()

				copied := make(chan struct{})
				go func() {
					_, _ = io.Copy(broker, client)
					_ = broker.Close()
					close(copied)
				}()
				_, _ = io.Copy(client, broker)
				_ = client.Close()
				<-copied
			}()
		}
	}()
	return u.String(), disconnect
}
