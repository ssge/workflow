package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	r1 "github.com/ssge/workflow/acceptance/release1"
	"github.com/ssge/workflow/internal/cli"
	"github.com/ssge/workflow/internal/mcpserver"
)

// Implementer contract: internal/cli.Run(ctx, args, stdout, stderr, getenv) int
// accepts args without argv[0]. --url overrides WORKFLOW_URL. Successful calls
// print one public API JSON object to stdout; --wait returns the terminal
// operation. A failed --wait exits nonzero and prints the failed operation or
// an API error envelope (including error.code and error.details.currentRevision).
// Mutations without --wait return a receipt.
// See the calls below for verb, flag, and positional-argument spelling.
//
// internal/mcpserver.New(baseURL string, client *http.Client) *server.MCPServer
// registers the tools called below. Tool args use the public HTTP names (IDs
// are instanceId, taskId and operationId; the by-key lookup uses
// idempotencyKey). Reads return the public API JSON object as structured
// content or JSON text. A command may return a receipt or a terminal operation;
// get_operation returns the full operation, including domain failure details.
// Omitted idempotency keys generate fresh keys in both clients.
func TestL2Clients(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			h := l2Server(t, backend, 2*time.Minute)
			t.Run("L2_CLI_inspect_edit_conflict_task_retry", func(t *testing.T) { l2CLI(t, h) })
			t.Run("L2_MCP_inspect_edit_conflict_task_retry", func(t *testing.T) { l2MCP(t, h) })
			t.Run("L2_message_adapters_use_public_route", func(t *testing.T) { l2MessageAdapters(t, h) })
		})
	}
}

type l2Client struct {
	show     func(string) l2Instance
	history  func(string) l2Page[l2History]
	edit     func(string, int, string, string, bool) l2Op
	tasks    func(string) l2Page[l2Task]
	task     func(string) l2Task
	complete func(string) l2Op
	retry    func(string, int) l2Op
}

type l2History struct {
	InstanceID string
	Revision   int
	Kind       string
}

// Numeric equality is exact (no float64 or string coercion), while JSON may
// legitimately strip the trailing zero on 125.10.
func l2Number(t *testing.T, data json.RawMessage, want string) {
	t.Helper()
	got, ok := new(big.Rat).SetString(string(data))
	expected, _ := new(big.Rat).SetString(want)
	if !ok || !json.Valid(data) || got.Cmp(expected) != 0 {
		t.Fatalf("JSON number got %s, want %s", data, want)
	}
}

func l2RunFlow(t *testing.T, h l2HTTP, c l2Client, id, baselineID, decimal string) {
	t.Helper()
	taskID := h.openTask(t, id)
	baselineTask := h.openTask(t, baselineID)
	before := c.show(id)
	if before.InstanceID != id || before.Status != "RUNNING" || before.ProcessKey != l2Process ||
		before.Revision < 1 || string(before.Variables["amount"]) != `"125"` {
		t.Fatalf("unexpected client instance read: %+v", before)
	}

	key := l2Key()
	edit := l2Succeeded(t, c.edit(id, before.Revision, decimal, key, false))
	committed := h.instance(t, id)
	l2Number(t, committed.Variables["amount"], decimal)
	if _, exists := committed.Variables["obsolete"]; exists || committed.Revision != before.Revision+1 ||
		edit.Result.Revision != committed.Revision || edit.Result.InstanceID != id {
		t.Fatalf("patch should unset obsolete and commit one revision: instance %+v, edit %+v", committed, edit)
	}
	stale := c.edit(id, before.Revision, "999", "", true)
	if stale.Status != "FAILED" || stale.Error == nil || stale.Error.Code != "REVISION_CONFLICT" ||
		stale.Error.Details.CurrentRevision != committed.Revision {
		t.Fatalf("stale edit should surface REVISION_CONFLICT at r%d: %+v, error: %+v", committed.Revision, stale, stale.Error)
	}
	unchanged := h.instance(t, id)
	l2Number(t, unchanged.Variables["amount"], decimal)
	if unchanged.Revision != committed.Revision {
		t.Fatalf("stale edit advanced revision from %d to %d", committed.Revision, unchanged.Revision)
	}
	history := c.history(id).Items
	if len(history) == 0 || history[0].Kind != "STARTED" {
		t.Fatalf("missing start in client history: %+v", history)
	}
	last := history[len(history)-1]
	if last.InstanceID != id || last.Kind != "VARIABLES_EDITED" || last.Revision != committed.Revision {
		t.Fatalf("missing committed edit in client history: %+v", history)
	}

	tasks := c.tasks(id).Items
	if len(tasks) != 1 || tasks[0].TaskID != taskID || tasks[0].InstanceID != id || tasks[0].Status != "OPEN" {
		t.Fatalf("filtered client inbox: %+v; want only open task %s", tasks, taskID)
	}
	task := c.task(taskID)
	var caller, executions, defaultSelect, unicodeLabel bool
	for _, component := range task.Components {
		caller = caller || component.Text == "Caller says: hello"
		executions = executions || component.Text == "Execution: 0"
		defaultSelect = defaultSelect || (component.Key == "command" && component.Value == "continue")
		unicodeLabel = unicodeLabel || (component.Key == "text_command" && component.Label == "или пък команда")
	}
	if task.TaskID != taskID || task.Status != "OPEN" || !caller || !executions || !defaultSelect || !unicodeLabel {
		t.Fatalf("client did not read the pinned resolved P1 form: %+v", task)
	}
	complete := l2Succeeded(t, c.complete(taskID))
	if complete.Result.TaskID != taskID || complete.Result.InstanceID != id {
		t.Fatalf("wrong task completion result: %+v", complete)
	}
	l2Succeeded(t, h.command(t, "/v1/tasks/"+url.PathEscape(baselineTask)+"/complete", l2Key(),
		json.RawMessage(`{"fields":{"text_command":"terminate"}}`)))
	baseline := h.awaitStatus(t, baselineID, "COMPLETED")
	l2Number(t, baseline.Variables["executionCount"], "1")
	if string(baseline.Variables["decision"]) != `"break"` {
		t.Fatalf("API-only submission did not achieve P1: %+v", baseline)
	}
	outcome := h.awaitStatus(t, id, "COMPLETED")
	if string(outcome.Variables["executionCount"]) != string(baseline.Variables["executionCount"]) ||
		string(outcome.Variables["decision"]) != string(baseline.Variables["decision"]) {
		t.Fatalf("client outcome (%s, %s) != API-only P1 outcome (%s, %s)", outcome.Variables["executionCount"],
			outcome.Variables["decision"], baseline.Variables["executionCount"], baseline.Variables["decision"])
	}

	l2Succeeded(t, h.command(t, "/v1/deployments", l2Key(), map[string]any{"files": []r1.File{
		{Name: "l2-repair.bpmn", Content: l2IncidentModel},
	}}))
	incidentID := h.start(t, "L2_Repair", map[string]any{"amount": "bad"})
	incident := h.awaitStatus(t, incidentID, "INCIDENT")
	if incident.Incident == nil || incident.Incident.Code != "EVALUATION_ERROR" {
		t.Fatalf("expected evaluation incident: %+v", incident)
	}
	fixed := l2Succeeded(t, c.edit(incidentID, incident.Revision, "41", l2Key(), false))
	l2Succeeded(t, c.retry(incidentID, fixed.Result.Revision))
	final := h.awaitStatus(t, incidentID, "COMPLETED")
	l2Number(t, final.Variables["result"], "42")
	if final.Incident != nil {
		t.Fatalf("retry left an incident: %+v", final.Incident)
	}
}

func l2CLIResult[T any](t *testing.T, h l2HTTP, args ...string) T {
	t.Helper()
	stdout, stderr, status := l2RunCLI(h, args...)
	if status != 0 {
		t.Fatalf("workflowctl %q: exit %d: stdout %s stderr %s", args, status, stdout, stderr)
	}
	var result T
	l2Decode(t, stdout, &result)
	return result
}

func l2RunCLI(h l2HTTP, args ...string) ([]byte, []byte, int) {
	var stdout, stderr bytes.Buffer
	status := cli.Run(h.ctx, args, &stdout, &stderr, func(key string) string {
		if key == "WORKFLOW_URL" {
			return h.base
		}
		return ""
	})
	return stdout.Bytes(), stderr.Bytes(), status
}

func l2CLI(t *testing.T, h l2HTTP) {
	fixtureDir := filepath.Join("..", "..", "acceptance", "release1", "p1-p4")
	readOp := func(id string) l2Op { return l2CLIResult[l2Op](t, h, "operations", "show", id) }
	wrongEnv := h
	wrongEnv.base = "http://127.0.0.1:0"
	deployed := l2CLIResult[l2Op](t, wrongEnv, "--url", h.base, "deploy", filepath.Join(fixtureDir, "flow-form.bpmn"),
		filepath.Join(fixtureDir, "form-textfield.form"), filepath.Join(fixtureDir, "looping_decision.dmn"))
	version := l2Succeeded(t, l2WaitOp(t, h.ctx, deployed, readOp)).Result.Version
	versions := l2CLIResult[l2Page[struct {
		Version int
		Label   string
	}]](t, h, "definitions", "versions", l2Process)
	if len(versions.Items) != 1 || versions.Items[0].Version != version || versions.Items[0].Label != "CURRENT" {
		t.Fatalf("deployment not visible via versions: %+v", versions)
	}
	started := l2CLIResult[l2Op](t, h, "instances", "start", l2Process, "--variables",
		`{"input":"hello","amount":"125","obsolete":true}`)
	id := l2Succeeded(t, l2WaitOp(t, h.ctx, started, readOp)).Result.InstanceID
	baseline := h.start(t, l2Process, map[string]any{"input": "hello"})
	list := []string{"instances", "list", "--process-key", l2Process, "--version", strconv.Itoa(version), "--status", "RUNNING", "--limit", "1"}
	first := l2CLIResult[l2Page[l2Instance]](t, h, list...)
	if first.NextCursor == "" {
		t.Fatalf("expected a CLI cursor: %+v", first)
	}
	second := l2CLIResult[l2Page[l2Instance]](t, h, append(list, "--cursor", first.NextCursor)...)
	l2CheckPages(t, first, second, id, baseline, version)

	c := l2Client{
		show: func(id string) l2Instance { return l2CLIResult[l2Instance](t, h, "instances", "show", id) },
		history: func(id string) l2Page[l2History] {
			return l2CLIResult[l2Page[l2History]](t, h, "instances", "history", id)
		},
		edit: func(id string, revision int, value, key string, failed bool) l2Op {
			args := []string{"instances", "edit", id, "--expected-revision", strconv.Itoa(revision),
				"--set", "amount=" + value, "--unset", "obsolete", "--wait"}
			if key != "" {
				args = append(args, "--idempotency-key", key)
			}
			if !failed {
				op := l2CLIResult[l2Op](t, h, args...)
				byKey := l2CLIResult[l2Op](t, h, "operations", "show", "--key", key)
				if byKey.OperationID == "" || byKey.OperationID != op.OperationID || byKey.Status != "SUCCEEDED" {
					t.Fatalf("lookup by encoded key %q did not recover edit %s: %+v", key, op.OperationID, byKey)
				}
				return op
			}
			stdout, stderr, status := l2RunCLI(h, args...)
			if status == 0 {
				t.Fatalf("stale --wait edit must exit nonzero: stdout %s stderr %s", stdout, stderr)
			}
			for _, data := range [][]byte{stdout, stderr} {
				var op l2Op
				if json.Unmarshal(data, &op) == nil && op.Error != nil {
					if op.Status == "" { // An error envelope is also valid on stderr.
						op.Status = "FAILED"
					}
					return op
				}
			}
			t.Fatalf("stale --wait edit did not print a JSON operation/error envelope: stdout %s stderr %s", stdout, stderr)
			return l2Op{}
		},
		tasks: func(id string) l2Page[l2Task] {
			return l2CLIResult[l2Page[l2Task]](t, h, "tasks", "list", "--instance-id", id, "--status", "OPEN")
		},
		task: func(id string) l2Task { return l2CLIResult[l2Task](t, h, "tasks", "show", id) },
		complete: func(id string) l2Op {
			return l2CLIResult[l2Op](t, h, "tasks", "complete", id, "--fields", `{"text_command":"terminate"}`, "--wait")
		},
		retry: func(id string, revision int) l2Op {
			return l2CLIResult[l2Op](t, h, "instances", "retry", id, "--expected-revision", strconv.Itoa(revision), "--wait")
		},
	}
	l2RunFlow(t, h, c, id, baseline, "125.10000000000000000001")
}

func l2NewMCP(t *testing.T, h l2HTTP) *mcpclient.Client {
	t.Helper()
	c, err := mcpclient.NewInProcessClient(mcpserver.New(h.base, h.client))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := c.Start(h.ctx); err != nil {
		t.Fatal(err)
	}
	_, err = c.Initialize(h.ctx, mcp.InitializeRequest{Params: mcp.InitializeParams{
		ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION, ClientInfo: mcp.Implementation{Name: "workflow-l2", Version: "1"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func l2MCPCall[T any](t *testing.T, ctx context.Context, c *mcpclient.Client, name string, args map[string]any) T {
	t.Helper()
	req := mcp.CallToolRequest{}
	req.Params.Name, req.Params.Arguments = name, args
	result, err := c.CallTool(ctx, req)
	if err != nil {
		t.Fatalf("MCP %s(%v): %v", name, args, err)
	}
	var data []byte
	if result.StructuredContent != nil {
		data = l2JSON(t, result.StructuredContent)
	} else {
		for _, content := range result.Content {
			if text, ok := mcp.AsTextContent(content); ok && json.Valid([]byte(text.Text)) {
				data = []byte(text.Text)
				break
			}
		}
	}
	var out T
	if !json.Valid(data) {
		t.Fatalf("MCP %s(%v) did not return an API JSON result: %+v", name, args, result)
	}
	l2Decode(t, data, &out)
	if op, ok := any(out).(l2Op); result.IsError && (!ok || op.Status != "FAILED") {
		t.Fatalf("unexpected MCP error %s(%v): %s", name, args, data)
	}
	return out
}

func l2MCP(t *testing.T, h l2HTTP) {
	c := l2NewMCP(t, h)
	h.deployFixture(t)
	id := h.start(t, l2Process, map[string]any{"input": "hello", "amount": "125", "obsolete": true})
	baseline := h.start(t, l2Process, map[string]any{"input": "hello"})
	version := h.instance(t, id).Version
	filters := map[string]any{"processKey": l2Process, "version": version, "status": "RUNNING", "limit": 1}
	first := l2MCPCall[l2Page[l2Instance]](t, h.ctx, c, "list_instances", filters)
	if first.NextCursor == "" {
		t.Fatalf("expected an MCP cursor: %+v", first)
	}
	filters["cursor"] = first.NextCursor
	second := l2MCPCall[l2Page[l2Instance]](t, h.ctx, c, "list_instances", filters)
	l2CheckPages(t, first, second, id, baseline, version)

	command := func(name string, args map[string]any) l2Op {
		op := l2MCPCall[l2Op](t, h.ctx, c, name, args)
		return l2WaitOp(t, h.ctx, op, func(id string) l2Op {
			return l2MCPCall[l2Op](t, h.ctx, c, "get_operation", map[string]any{"operationId": id})
		})
	}
	l2RunFlow(t, h, l2Client{
		show: func(id string) l2Instance {
			return l2MCPCall[l2Instance](t, h.ctx, c, "get_instance", map[string]any{"instanceId": id})
		},
		history: func(id string) l2Page[l2History] {
			return l2MCPCall[l2Page[l2History]](t, h.ctx, c, "get_history", map[string]any{"instanceId": id})
		},
		edit: func(id string, revision int, value, key string, _ bool) l2Op {
			args := map[string]any{"instanceId": id, "expectedRevision": revision,
				"set": map[string]any{"amount": json.Number(value)}, "unset": []string{"obsolete"}}
			if key != "" {
				args["idempotencyKey"] = key
			}
			op := command("edit_variables", args)
			if key != "" {
				byID := l2MCPCall[l2Op](t, h.ctx, c, "get_operation", map[string]any{"operationId": op.OperationID})
				if byID.OperationID != op.OperationID || byID.Status != op.Status || byID.Result != op.Result {
					t.Fatalf("MCP lookup by ID did not recover edit %s: %+v", op.OperationID, byID)
				}
				byKey := l2MCPCall[l2Op](t, h.ctx, c, "get_operation", map[string]any{"idempotencyKey": key})
				if byKey.OperationID == "" || byKey.OperationID != op.OperationID || byKey.Status != op.Status {
					t.Fatalf("MCP lookup by encoded key %q did not recover edit %s: %+v", key, op.OperationID, byKey)
				}
			}
			return op
		},
		tasks: func(id string) l2Page[l2Task] {
			return l2MCPCall[l2Page[l2Task]](t, h.ctx, c, "list_tasks", map[string]any{"instanceId": id, "status": "OPEN"})
		},
		task: func(id string) l2Task {
			return l2MCPCall[l2Task](t, h.ctx, c, "get_task", map[string]any{"taskId": id})
		},
		complete: func(id string) l2Op {
			return command("complete_task", map[string]any{"taskId": id, "fields": map[string]any{"text_command": "terminate"}})
		},
		retry: func(id string, revision int) l2Op {
			return command("retry_incident", map[string]any{"instanceId": id, "expectedRevision": revision})
		},
	}, id, baseline, "125.10")
}

func l2CheckPages(t *testing.T, first, second l2Page[l2Instance], a, b string, version int) {
	t.Helper()
	if len(first.Items) != 1 || len(second.Items) != 1 || second.NextCursor != "" {
		t.Fatalf("expected two single-row pages: %+v, %+v", first, second)
	}
	one, two := first.Items[0], second.Items[0]
	if !((one.InstanceID == a && two.InstanceID == b) || (one.InstanceID == b && two.InstanceID == a)) ||
		one.Status != "RUNNING" || two.Status != "RUNNING" || one.Version != version || two.Version != version {
		t.Fatalf("wrong list filter or pagination: %+v, %+v", one, two)
	}
}

// Observe the POST on its way to the real server, regardless of whether 2D is
// present. In particular this test never implements a substitute /messages.
func l2MessageAdapters(t *testing.T, h l2HTTP) {
	target, err := url.Parse(h.base)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	type observed struct{ path, key, body string }
	requests := make(chan observed, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var body bytes.Buffer
			if _, err := body.ReadFrom(r.Body); err != nil {
				t.Error(err)
			}
			select {
			case requests <- observed{r.URL.Path, r.Header.Get("Idempotency-Key"), body.String()}:
			default:
				t.Error("too many message POST attempts")
			}
			r.Body = io.NopCloser(&body)
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	h.base = server.URL
	check := func(client string) string {
		t.Helper()
		select {
		case request := <-requests:
			var message struct {
				MessageName, CorrelationKey string
				Variables                   map[string]json.RawMessage
			}
			l2Decode(t, []byte(request.body), &message)
			if request.path != "/v1/messages" || request.key == "" || message.MessageName != "PaymentReceived" ||
				message.CorrelationKey != "order-42" || string(message.Variables["note"]) != `"paid"` {
				t.Fatalf("%s did not forward the public correlate command: %+v", client, request)
			}
			return request.key
		default:
			t.Fatalf("%s did not POST a message", client)
			return ""
		}
	}
	l2RunCLI(h, "messages", "send", "--name", "PaymentReceived", "--correlation-key", "order-42", "--variables", `{"note":"paid"}`)
	cliKey := check("CLI")
	c := l2NewMCP(t, h)
	req := mcp.CallToolRequest{}
	req.Params.Name = "correlate_message"
	req.Params.Arguments = map[string]any{"messageName": "PaymentReceived", "correlationKey": "order-42", "variables": map[string]any{"note": "paid"}}
	_, _ = c.CallTool(h.ctx, req)
	if mcpKey := check("MCP"); mcpKey == cliKey {
		t.Fatalf("unrelated calls generated the same idempotency key %q", mcpKey)
	}
}
