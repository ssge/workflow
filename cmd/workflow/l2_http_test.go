package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	r1 "github.com/ssge/workflow/acceptance/release1"
	"github.com/ssge/workflow/internal/testdb"
)

const l2Process = "Process_Collect_from_Form"

const l2IncidentModel = `<definitions xmlns="http://www.omg.org/spec/BPMN/20100524/MODEL" xmlns:z="http://camunda.org/schema/zeebe/1.0">
  <process id="L2_Repair" isExecutable="true">
    <startEvent id="begin"/>
    <scriptTask id="add"><extensionElements><z:script expression="= amount + 1" resultVariable="result"/></extensionElements></scriptTask>
    <endEvent id="end"/>
    <sequenceFlow id="one" sourceRef="begin" targetRef="add"/>
    <sequenceFlow id="two" sourceRef="add" targetRef="end"/>
  </process>
</definitions>`

type l2HTTP struct {
	ctx    context.Context
	base   string
	client *http.Client
}

type l2Failure struct {
	Code    string
	Details struct{ CurrentRevision int }
}

type l2Op struct {
	OperationID string
	Status      string
	Error       *l2Failure
	Result      struct {
		InstanceID string
		ProcessKey string
		TaskID     string
		Version    int
		Revision   int
	}
}

type l2Instance struct {
	InstanceID string
	ProcessKey string
	Version    int
	Status     string
	Revision   int
	Variables  map[string]json.RawMessage
	Incident   *l2Failure
}

type l2Task struct {
	TaskID     string
	InstanceID string
	Status     string
	Components []struct{ Key, Label, Text, Value string }
}

type l2Page[T any] struct {
	Items      []T
	NextCursor string
}

func l2Scratch(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(".", ".l2-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

func l2Connection(t *testing.T, backend string) string {
	t.Helper()
	if backend == "postgres" {
		dsn := os.Getenv("WORKFLOW_TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("set WORKFLOW_TEST_POSTGRES_DSN to run PostgreSQL L2 contracts")
		}
		return testdb.PostgresSchema(t, dsn)
	}
	return filepath.Join(l2Scratch(t), "workflow.db")
}

func l2Server(t *testing.T, backend string, timeout time.Duration) l2HTTP {
	t.Helper()
	connection := l2Connection(t, backend)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	done := make(chan struct{})
	var serveErr error
	go func() {
		defer close(done)
		serveErr = serve(ctx, config{driver: backend, connection: connection, runners: 2,
			lease: 30 * time.Second, poll: 25 * time.Millisecond}, listener)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		if serveErr != nil {
			t.Errorf("workflow server: %v", serveErr)
		}
	})
	h := l2HTTP{ctx, "http://" + listener.Addr().String(), &http.Client{Timeout: 10 * time.Second}}
	h.get(t, "/v1/tasks", &l2Page[l2Task]{})
	return h
}

func (h l2HTTP) request(t *testing.T, method, path, key string, payload any, status int) ([]byte, http.Header) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(l2JSON(t, payload))
	}
	req, err := http.NewRequestWithContext(h.ctx, method, h.base+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != status {
		t.Fatalf("%s %s: got HTTP %d, want %d: %s", method, path, resp.StatusCode, status, data)
	}
	return data, resp.Header
}

func (h l2HTTP) get(t *testing.T, path string, out any) {
	t.Helper()
	data, _ := h.request(t, http.MethodGet, path, "", nil, 200)
	l2Decode(t, data, out)
}

func (h l2HTTP) command(t *testing.T, path, key string, payload any) l2Op {
	t.Helper()
	data, _ := h.request(t, http.MethodPost, path, key, payload, 202)
	var op l2Op
	l2Decode(t, data, &op)
	return l2WaitOp(t, h.ctx, op, func(id string) l2Op {
		var read l2Op
		h.get(t, "/v1/operations/"+url.PathEscape(id), &read)
		return read
	})
}

func l2JSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func l2Decode(t *testing.T, data []byte, out any) {
	t.Helper()
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("invalid JSON result %q: %v", data, err)
	}
}

func l2Key() string {
	var entropy [16]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		panic(err)
	}
	return fmt.Sprintf("l2/%x", entropy)
}

func l2Wait(t *testing.T, parent context.Context, what string, ready func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", what, ctx.Err())
		}
	}
}

func l2WaitOp(t *testing.T, ctx context.Context, op l2Op, read func(string) l2Op) l2Op {
	t.Helper()
	id := op.OperationID
	if id == "" {
		t.Fatalf("missing operation ID: %+v", op)
	}
	if op.Status == "PENDING" {
		l2Wait(t, ctx, "operation "+id, func() bool {
			op = read(id)
			return op.Status != "PENDING"
		})
	}
	if op.OperationID != id || (op.Status != "SUCCEEDED" && op.Status != "FAILED") {
		t.Fatalf("invalid terminal receipt for %s: %+v", id, op)
	}
	return op
}

func l2Succeeded(t *testing.T, op l2Op) l2Op {
	t.Helper()
	if op.Status != "SUCCEEDED" || op.Error != nil {
		t.Fatalf("operation %s did not succeed: %+v, error: %+v", op.OperationID, op, op.Error)
	}
	return op
}

func (h l2HTTP) deployFixture(t *testing.T) {
	t.Helper()
	files, err := r1.FixtureFiles()
	if err != nil {
		t.Fatal(err)
	}
	l2Succeeded(t, h.command(t, "/v1/deployments", l2Key(), map[string]any{"files": files}))
}

func (h l2HTTP) start(t *testing.T, process string, variables map[string]any) string {
	t.Helper()
	return l2Succeeded(t, h.command(t, "/v1/instances", l2Key(), map[string]any{
		"processKey": process, "variables": variables,
	})).Result.InstanceID
}

func (h l2HTTP) instance(t *testing.T, id string) l2Instance {
	t.Helper()
	var in l2Instance
	h.get(t, "/v1/instances/"+url.PathEscape(id), &in)
	return in
}

func (h l2HTTP) awaitStatus(t *testing.T, id, status string) l2Instance {
	t.Helper()
	var in l2Instance
	l2Wait(t, h.ctx, id+" to reach "+status, func() bool {
		in = h.instance(t, id)
		return in.Status == status
	})
	return in
}

func (h l2HTTP) openTask(t *testing.T, id string) string {
	t.Helper()
	var page l2Page[l2Task]
	l2Wait(t, h.ctx, "open task for "+id, func() bool {
		h.get(t, "/v1/tasks?status=OPEN&instanceId="+url.QueryEscape(id), &page)
		return len(page.Items) == 1
	})
	return page.Items[0].TaskID
}
