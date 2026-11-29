// Package mcpserver exposes the public workflow HTTP API as Model Context
// Protocol tools. Each tool is a thin adapter over one route; it holds no
// state and no database configuration.
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/ssge/workflow/internal/apiclient"
)

// Version is reported to MCP clients during initialization.
const Version = "0.2.0"

const instructions = `Tools mirror the workflow HTTP API (/v1). Reads return the API JSON object.
Commands (deploy, start_instance, edit_variables, retry_incident, complete_task,
correlate_message) return an operation receipt: accepted is not success. Poll
get_operation with the operationId until status is SUCCEEDED or FAILED; a FAILED
operation carries error.code and error.details (for example REVISION_CONFLICT with
details.currentRevision). Omitting idempotencyKey generates a fresh key, i.e. a new
command; reuse the same key and identical arguments only to retry an unconfirmed
submission. Never resubmit an edit with a newer expectedRevision without re-reading
the instance and deciding again.`

type tools struct {
	client *apiclient.Client
}

// New returns an MCP server whose tools call the workflow API at baseURL.
func New(baseURL string, client *http.Client) *server.MCPServer {
	t := &tools{client: &apiclient.Client{BaseURL: baseURL, HTTP: client}}
	s := server.NewMCPServer("workflow", Version,
		server.WithToolCapabilities(false),
		server.WithInstructions(instructions),
		server.WithRecovery(),
	)
	for _, tool := range t.definitions() {
		s.AddTool(tool.tool, tool.handler)
	}
	return s
}

type definition struct {
	tool    mcp.Tool
	handler server.ToolHandlerFunc
}

const (
	pageProperties = `"limit":{"type":"integer","minimum":1,"maximum":200,"description":"Page size (default 50)."},
"cursor":{"type":"string","description":"nextCursor from the previous page with the same filters."}`
	keyProperty = `"idempotencyKey":{"type":"string","minLength":1,"maxLength":128,"description":"Optional producer key; omitted means a fresh key (a new command)."}`
)

func schema(properties string, required ...string) json.RawMessage {
	requiredJSON, _ := json.Marshal(required)
	if required == nil {
		requiredJSON = []byte(`[]`)
	}
	return json.RawMessage(`{"type":"object","properties":{` + properties + `},"required":` + string(requiredJSON) + `,"additionalProperties":false}`)
}

func readTool(name, description string, input json.RawMessage, handler server.ToolHandlerFunc) definition {
	return definition{mcp.NewTool(name, mcp.WithDescription(description), mcp.WithRawInputSchema(input),
		mcp.WithReadOnlyHintAnnotation(true), mcp.WithDestructiveHintAnnotation(false),
		mcp.WithOpenWorldHintAnnotation(false)), handler}
}

func commandTool(name, description string, input json.RawMessage, handler server.ToolHandlerFunc) definition {
	return definition{mcp.NewTool(name, mcp.WithDescription(description), mcp.WithRawInputSchema(input),
		mcp.WithReadOnlyHintAnnotation(false), mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false)), handler}
}

func (t *tools) definitions() []definition {
	return []definition{
		commandTool("deploy", "Publish a bundle of BPMN, DMN and form files as a new process version (POST /v1/deployments). Returns a receipt.",
			schema(`"files":{"type":"array","minItems":1,"items":{"type":"object","properties":{"name":{"type":"string"},"content":{"type":"string","description":"Complete UTF-8 source text."}},"required":["name","content"],"additionalProperties":false}},`+keyProperty, "files"),
			t.deploy),
		readTool("list_definitions", "List published process keys with their head version and process name, in byte order of key (GET /v1/definitions).",
			schema(pageProperties),
			t.listDefinitions),
		readTool("get_definition_bpmn", "Read the original BPMN source of one exact version, diagram included (GET /v1/definitions/{processKey}/versions/{version}/bpmn).",
			schema(`"processKey":{"type":"string","minLength":1},"version":{"type":"integer","minimum":1}`, "processKey", "version"),
			t.getDefinitionBPMN),
		readTool("list_definition_versions", "List published versions of a process key, ascending (GET /v1/definitions/{processKey}/versions).",
			schema(`"processKey":{"type":"string","minLength":1},`+pageProperties, "processKey"),
			t.definitionVersions),
		commandTool("start_instance", "Start an instance on the current head version (POST /v1/instances). Returns a receipt.",
			schema(`"processKey":{"type":"string","minLength":1},"variables":{"type":"object","description":"Initial root variables."},"variablesJson":{"type":"string","description":"Alternative to variables: a JSON object as text, sent verbatim (exact decimals)."},`+keyProperty, "processKey"),
			t.startInstance),
		readTool("list_instances", "List instances with optional exact filters (GET /v1/instances).",
			schema(`"processKey":{"type":"string"},"version":{"type":"integer","minimum":1},"status":{"type":"string","enum":["RUNNING","INCIDENT","COMPLETED"]},`+pageProperties),
			t.listInstances),
		readTool("get_instance", "Read one instance: status, revision, variables and incident (GET /v1/instances/{instanceId}).",
			schema(`"instanceId":{"type":"string","minLength":1}`, "instanceId"),
			t.getInstance),
		readTool("get_history", "Read the transition journal of an instance in ascending revision order (GET /v1/instances/{instanceId}/history).",
			schema(`"instanceId":{"type":"string","minLength":1},`+pageProperties, "instanceId"),
			t.getHistory),
		readTool("get_positions", "Read an instance's live positions grouped by element and state at one committed revision (GET /v1/instances/{instanceId}/positions).",
			schema(`"instanceId":{"type":"string","minLength":1}`, "instanceId"),
			t.getPositions),
		commandTool("edit_variables", "Patch root variables against an expected revision (POST /v1/instances/{instanceId}/variables). Returns a receipt; a stale revision fails with REVISION_CONFLICT.",
			schema(`"instanceId":{"type":"string","minLength":1},"expectedRevision":{"type":"integer","minimum":0},"set":{"type":"object","description":"Keys to set to JSON values (explicit null is a value)."},"setJson":{"type":"string","description":"Alternative to set: a JSON object as text, sent verbatim (exact decimals)."},"unset":{"type":"array","items":{"type":"string"},"description":"Keys to delete."},`+keyProperty, "instanceId", "expectedRevision"),
			t.editVariables),
		commandTool("retry_incident", "Retry the failed step of an instance in INCIDENT against an expected revision (POST /v1/instances/{instanceId}/retry). Returns a receipt.",
			schema(`"instanceId":{"type":"string","minLength":1},"expectedRevision":{"type":"integer","minimum":0},`+keyProperty, "instanceId", "expectedRevision"),
			t.retryIncident),
		readTool("list_tasks", "List user tasks (GET /v1/tasks); status defaults to OPEN and sort to createdAsc. Due filters match dated tasks only.",
			schema(`"instanceId":{"type":"string"},"elementId":{"type":"string"},"status":{"type":"string","enum":["OPEN","COMPLETED","CANCELLED"]},"sort":{"type":"string","enum":["createdAsc","createdDesc","dueAsc"]},"dueFrom":{"type":"string","format":"date-time","description":"Inclusive RFC 3339 lower bound on dueAt."},"dueBefore":{"type":"string","format":"date-time","description":"Exclusive RFC 3339 upper bound on dueAt."},"hasDueAt":{"type":"boolean","description":"Keep only dated (true) or undated (false) tasks."},`+pageProperties),
			t.listTasks),
		readTool("get_task", "Read a task with its saved resolved form components (GET /v1/tasks/{taskId}).",
			schema(`"taskId":{"type":"string","minLength":1}`, "taskId"),
			t.getTask),
		commandTool("complete_task", "Submit string field values for an open task (POST /v1/tasks/{taskId}/complete). Returns a receipt.",
			schema(`"taskId":{"type":"string","minLength":1},"fields":{"type":"object","additionalProperties":{"type":"string"}},`+keyProperty, "taskId"),
			t.completeTask),
		readTool("get_operation", "Read a command outcome by operationId, or recover it by the producer's idempotencyKey (GET /v1/operations/{id} or /v1/operations/by-key/{key}).",
			schema(`"operationId":{"type":"string","minLength":1},"idempotencyKey":{"type":"string","minLength":1,"maxLength":128}`),
			t.getOperation),
		commandTool("correlate_message", "Correlate one message to the wait subscribed to (messageName, correlationKey) (POST /v1/messages). Returns a receipt.",
			schema(`"messageName":{"type":"string","minLength":1},"correlationKey":{"type":"string","minLength":1},"variables":{"type":"object"},"variablesJson":{"type":"string","description":"Alternative to variables: a JSON object as text, sent verbatim."},`+keyProperty, "messageName", "correlationKey"),
			t.correlateMessage),
	}
}

type arguments map[string]any

type argumentError string

func (e argumentError) Error() string { return string(e) }

func (a arguments) str(name string, required bool) (string, error) {
	value, ok := a[name]
	if !ok || value == nil {
		if required {
			return "", argumentError(name + " is required")
		}
		return "", nil
	}
	text, ok := value.(string)
	if !ok || (required && text == "") {
		return "", argumentError(name + " must be a non-empty string")
	}
	return text, nil
}

func (a arguments) integer(name string, required bool) (string, bool, error) {
	value, ok := a[name]
	if !ok || value == nil {
		if required {
			return "", false, argumentError(name + " is required")
		}
		return "", false, nil
	}
	switch n := value.(type) {
	case float64:
		if n == math.Trunc(n) && math.Abs(n) < 1<<53 {
			return strconv.FormatInt(int64(n), 10), true, nil
		}
	case json.Number:
		if _, err := n.Int64(); err == nil {
			return n.String(), true, nil
		}
	case string:
		if _, err := strconv.ParseInt(n, 10, 64); err == nil {
			return n, true, nil
		}
	}
	return "", false, argumentError(name + " must be an integer")
}

// object returns the JSON object argument name, or its <name>Json text form.
func (a arguments) object(name string, fallback string) (json.RawMessage, error) {
	value, hasValue := a[name]
	text, hasText := a[name+"Json"]
	switch {
	case hasValue && hasText:
		return nil, argumentError("give either " + name + " or " + name + "Json")
	case hasText:
		s, ok := text.(string)
		trimmed := bytes.TrimSpace([]byte(s))
		if !ok || !json.Valid(trimmed) || len(trimmed) == 0 || trimmed[0] != '{' {
			return nil, argumentError(name + "Json must be a JSON object as text")
		}
		return json.RawMessage(trimmed), nil
	case hasValue && value != nil:
		if _, ok := value.(map[string]any); !ok {
			return nil, argumentError(name + " must be an object")
		}
		data, err := json.Marshal(value)
		if err != nil {
			return nil, argumentError(name + ": " + err.Error())
		}
		return data, nil
	}
	if fallback == "" {
		return nil, nil
	}
	return json.RawMessage(fallback), nil
}

func (a arguments) key() (string, error) {
	key, err := a.str("idempotencyKey", false)
	if err != nil {
		return "", err
	}
	if key == "" {
		key = apiclient.NewKey("mcp")
	}
	return key, nil
}

func args(req mcp.CallToolRequest) arguments {
	if values := req.GetArguments(); values != nil {
		return values
	}
	return arguments{}
}

func jsonResult(data json.RawMessage, isError bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content:           []mcp.Content{mcp.NewTextContent(string(data))},
		StructuredContent: data,
		IsError:           isError,
	}
}

func errorResult(err error) *mcp.CallToolResult {
	var apiErr *apiclient.Error
	if errors.As(err, &apiErr) && len(apiErr.Body) > 0 {
		return jsonResult(apiErr.Body, true)
	}
	var unconfirmed *apiclient.UnconfirmedError
	if errors.As(err, &unconfirmed) {
		return mcp.NewToolResultError(fmt.Sprintf("%v. Recover the receipt with get_operation idempotencyKey=%q.", err, unconfirmed.Key))
	}
	return mcp.NewToolResultError(err.Error())
}

func (t *tools) read(ctx context.Context, path string, query url.Values) (*mcp.CallToolResult, error) {
	data, err := t.client.Get(ctx, path, query)
	if err != nil {
		return errorResult(err), nil
	}
	return jsonResult(data, false), nil
}

func (t *tools) page(ctx context.Context, a arguments, path string, query url.Values) (*mcp.CallToolResult, error) {
	if query == nil {
		query = url.Values{}
	}
	limit, ok, err := a.integer("limit", false)
	if err != nil {
		return errorResult(err), nil
	}
	if ok {
		query.Set("limit", limit)
	}
	cursor, err := a.str("cursor", false)
	if err != nil {
		return errorResult(err), nil
	}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	return t.read(ctx, path, query)
}

func (t *tools) command(ctx context.Context, a arguments, path string, body any) (*mcp.CallToolResult, error) {
	key, err := a.key()
	if err != nil {
		return errorResult(err), nil
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return errorResult(err), nil
	}
	op, err := t.client.Command(ctx, path, key, payload)
	if err != nil {
		return errorResult(err), nil
	}
	return jsonResult(op.Raw, false), nil
}

func (t *tools) deploy(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	var body struct {
		Files []struct {
			Name    *string `json:"name"`
			Content *string `json:"content"`
		} `json:"files"`
	}
	data, err := json.Marshal(map[string]any{"files": a["files"]})
	if err == nil {
		err = json.Unmarshal(data, &body)
	}
	if err != nil || len(body.Files) == 0 {
		return errorResult(argumentError("files must be a non-empty array of {name, content}")), nil
	}
	for _, file := range body.Files {
		if file.Name == nil || file.Content == nil {
			return errorResult(argumentError("each file needs name and content strings")), nil
		}
	}
	return t.command(ctx, a, "/v1/deployments", body)
}

func (t *tools) listDefinitions(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return t.page(ctx, args(req), "/v1/definitions", nil)
}

func (t *tools) getDefinitionBPMN(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	key, err := a.str("processKey", true)
	if err != nil {
		return errorResult(err), nil
	}
	version, _, err := a.integer("version", true)
	if err != nil {
		return errorResult(err), nil
	}
	return t.read(ctx, apiclient.Path("definitions", key, "versions", version, "bpmn"), nil)
}

func (t *tools) definitionVersions(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	key, err := a.str("processKey", true)
	if err != nil {
		return errorResult(err), nil
	}
	return t.page(ctx, a, apiclient.Path("definitions", key, "versions"), nil)
}

func (t *tools) startInstance(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	key, err := a.str("processKey", true)
	if err != nil {
		return errorResult(err), nil
	}
	variables, err := a.object("variables", "")
	if err != nil {
		return errorResult(err), nil
	}
	return t.command(ctx, a, "/v1/instances", struct {
		ProcessKey string          `json:"processKey"`
		Variables  json.RawMessage `json:"variables,omitempty"`
	}{key, variables})
}

func (t *tools) listInstances(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	query := url.Values{}
	for _, name := range []string{"processKey", "status"} {
		value, err := a.str(name, false)
		if err != nil {
			return errorResult(err), nil
		}
		if value != "" {
			query.Set(name, value)
		}
	}
	version, ok, err := a.integer("version", false)
	if err != nil {
		return errorResult(err), nil
	}
	if ok {
		query.Set("version", version)
	}
	return t.page(ctx, a, "/v1/instances", query)
}

func (t *tools) getInstance(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id, err := args(req).str("instanceId", true)
	if err != nil {
		return errorResult(err), nil
	}
	return t.read(ctx, apiclient.Path("instances", id), nil)
}

func (t *tools) getHistory(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	id, err := a.str("instanceId", true)
	if err != nil {
		return errorResult(err), nil
	}
	return t.page(ctx, a, apiclient.Path("instances", id, "history"), nil)
}

func (t *tools) getPositions(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id, err := args(req).str("instanceId", true)
	if err != nil {
		return errorResult(err), nil
	}
	return t.read(ctx, apiclient.Path("instances", id, "positions"), nil)
}

func (t *tools) editVariables(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	id, err := a.str("instanceId", true)
	if err != nil {
		return errorResult(err), nil
	}
	revision, _, err := a.integer("expectedRevision", true)
	if err != nil {
		return errorResult(err), nil
	}
	set, err := a.object("set", "{}")
	if err != nil {
		return errorResult(err), nil
	}
	unset := []string{}
	if raw, ok := a["unset"]; ok && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return errorResult(argumentError("unset must be an array of strings")), nil
		}
		for _, item := range list {
			name, ok := item.(string)
			if !ok {
				return errorResult(argumentError("unset must be an array of strings")), nil
			}
			unset = append(unset, name)
		}
	}
	return t.command(ctx, a, apiclient.Path("instances", id, "variables"), struct {
		ExpectedRevision json.RawMessage `json:"expectedRevision"`
		Set              json.RawMessage `json:"set"`
		Unset            []string        `json:"unset"`
	}{json.RawMessage(revision), set, unset})
}

func (t *tools) retryIncident(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	id, err := a.str("instanceId", true)
	if err != nil {
		return errorResult(err), nil
	}
	revision, _, err := a.integer("expectedRevision", true)
	if err != nil {
		return errorResult(err), nil
	}
	return t.command(ctx, a, apiclient.Path("instances", id, "retry"), struct {
		ExpectedRevision json.RawMessage `json:"expectedRevision"`
	}{json.RawMessage(revision)})
}

func (t *tools) listTasks(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	query := url.Values{}
	for _, name := range []string{"instanceId", "elementId", "status", "sort", "dueFrom", "dueBefore"} {
		value, err := a.str(name, false)
		if err != nil {
			return errorResult(err), nil
		}
		if value != "" {
			query.Set(name, value)
		}
	}
	switch value := a["hasDueAt"].(type) {
	case nil:
	case bool:
		query.Set("hasDueAt", strconv.FormatBool(value))
	default:
		return errorResult(argumentError("hasDueAt must be a boolean")), nil
	}
	return t.page(ctx, a, "/v1/tasks", query)
}

func (t *tools) getTask(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id, err := args(req).str("taskId", true)
	if err != nil {
		return errorResult(err), nil
	}
	return t.read(ctx, apiclient.Path("tasks", id), nil)
}

func (t *tools) completeTask(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	id, err := a.str("taskId", true)
	if err != nil {
		return errorResult(err), nil
	}
	fields, err := a.object("fields", "{}")
	if err != nil {
		return errorResult(err), nil
	}
	return t.command(ctx, a, apiclient.Path("tasks", id, "complete"), struct {
		Fields json.RawMessage `json:"fields"`
	}{fields})
}

func (t *tools) getOperation(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	id, err := a.str("operationId", false)
	if err != nil {
		return errorResult(err), nil
	}
	key, err := a.str("idempotencyKey", false)
	if err != nil {
		return errorResult(err), nil
	}
	switch {
	case (id == "") == (key == ""):
		return errorResult(argumentError("give exactly one of operationId or idempotencyKey")), nil
	case key != "":
		return t.read(ctx, apiclient.Path("operations", "by-key", key), nil)
	default:
		return t.read(ctx, apiclient.Path("operations", id), nil)
	}
}

func (t *tools) correlateMessage(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	name, err := a.str("messageName", true)
	if err != nil {
		return errorResult(err), nil
	}
	correlationKey, err := a.str("correlationKey", true)
	if err != nil {
		return errorResult(err), nil
	}
	variables, err := a.object("variables", "{}")
	if err != nil {
		return errorResult(err), nil
	}
	return t.command(ctx, a, "/v1/messages", struct {
		MessageName    string          `json:"messageName"`
		CorrelationKey string          `json:"correlationKey"`
		Variables      json.RawMessage `json:"variables"`
	}{name, correlationKey, variables})
}
