// Package apiclient is the HTTP-only client shared by workflowctl and the MCP
// server. It speaks the public /v1 API and never touches the store directly.
package apiclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultBaseURL is used when neither a flag nor WORKFLOW_URL names a server.
const DefaultBaseURL = "http://localhost:8080"

// Client calls one workflow server. A nil HTTP client uses http.DefaultClient.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// Error is a non-success HTTP response, normally carrying the public
// {"error":{code,message,details?}} envelope in Body.
type Error struct {
	Status int
	Code   string
	Body   json.RawMessage
}

func (e *Error) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("HTTP %d %s", e.Status, e.Code)
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

// UnconfirmedError reports a command whose admission could not be confirmed
// after retrying with the same idempotency key.
type UnconfirmedError struct {
	Key string
	Err error
}

func (e *UnconfirmedError) Error() string {
	return fmt.Sprintf("admission not confirmed for idempotency key %q: %v", e.Key, e.Err)
}

func (e *UnconfirmedError) Unwrap() error { return e.Err }

// Operation is a receipt or operation read. Raw holds the exact API body.
type Operation struct {
	OperationID string
	Status      string
	Raw         json.RawMessage
}

// Terminal reports whether the operation has a final outcome.
func (o Operation) Terminal() bool { return o.Status == "SUCCEEDED" || o.Status == "FAILED" }

// NewKey returns a fresh idempotency key for one caller intention.
func NewKey(prefix string) string {
	var entropy [16]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		panic(err)
	}
	return prefix + "-" + hex.EncodeToString(entropy[:])
}

// Path joins escaped path segments below /v1.
func Path(segments ...string) string {
	var b strings.Builder
	b.WriteString("/v1")
	for _, segment := range segments {
		b.WriteByte('/')
		b.WriteString(url.PathEscape(segment))
	}
	return b.String()
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, key string, body []byte) (int, []byte, error) {
	target := strings.TrimRight(c.BaseURL, "/") + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, bytes.TrimSpace(data), nil
}

func apiError(status int, body []byte) *Error {
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	failure := &Error{Status: status}
	if json.Valid(body) {
		failure.Body = json.RawMessage(body)
		if json.Unmarshal(body, &envelope) == nil {
			failure.Code = envelope.Error.Code
		}
	}
	return failure
}

// Get performs one read and returns the exact 200 body.
func (c *Client) Get(ctx context.Context, path string, query url.Values) (json.RawMessage, error) {
	status, body, err := c.do(ctx, http.MethodGet, path, query, "", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK || !json.Valid(body) {
		return nil, apiError(status, body)
	}
	return json.RawMessage(body), nil
}

// Command admits a mutating POST. Transport failures and 503 are retried with
// the same key and payload; any other non-202 status is returned as *Error.
// HTTP 202 is a receipt, never success.
func (c *Client) Command(ctx context.Context, path, key string, body []byte) (Operation, error) {
	delay := 100 * time.Millisecond
	var last error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			if err := sleep(ctx, delay); err != nil {
				return Operation{}, &UnconfirmedError{Key: key, Err: errors.Join(last, err)}
			}
			delay *= 2
		}
		status, data, err := c.do(ctx, http.MethodPost, path, nil, key, body)
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return Operation{}, &UnconfirmedError{Key: key, Err: err}
			}
			last = err
			continue
		case status == http.StatusServiceUnavailable:
			last = apiError(status, data)
			continue
		case status != http.StatusAccepted:
			return Operation{}, apiError(status, data)
		}
		return decodeOperation(data)
	}
	return Operation{}, &UnconfirmedError{Key: key, Err: last}
}

func decodeOperation(data []byte) (Operation, error) {
	var op struct {
		OperationID string `json:"operationId"`
		Status      string `json:"status"`
	}
	if err := json.Unmarshal(data, &op); err != nil || op.OperationID == "" {
		return Operation{}, fmt.Errorf("invalid operation body %q", data)
	}
	return Operation{OperationID: op.OperationID, Status: op.Status, Raw: json.RawMessage(data)}, nil
}

// Operation reads one operation by ID.
func (c *Client) Operation(ctx context.Context, id string) (Operation, error) {
	data, err := c.Get(ctx, Path("operations", id), nil)
	if err != nil {
		return Operation{}, err
	}
	return decodeOperation(data)
}

// OperationByKey recovers a receipt by the producer's idempotency key.
func (c *Client) OperationByKey(ctx context.Context, key string) (Operation, error) {
	data, err := c.Get(ctx, Path("operations", "by-key", key), nil)
	if err != nil {
		return Operation{}, err
	}
	return decodeOperation(data)
}

// Wait polls a receipt with backoff until it is SUCCEEDED or FAILED.
func (c *Client) Wait(ctx context.Context, op Operation) (Operation, error) {
	delay := 25 * time.Millisecond
	for !op.Terminal() {
		if err := sleep(ctx, delay); err != nil {
			return op, err
		}
		delay = min(2*delay, time.Second)
		next, err := c.Operation(ctx, op.OperationID)
		if err != nil {
			var failure *Error
			if (errors.As(err, &failure) && failure.Status != http.StatusServiceUnavailable) || ctx.Err() != nil {
				return op, err
			}
			continue
		}
		op = next
	}
	return op, nil
}

func sleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
