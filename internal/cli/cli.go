// Package cli implements workflowctl, a thin command-line adapter over the
// public workflow HTTP API. It prints public API JSON objects to stdout.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ssge/workflow/internal/apiclient"
)

const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

const usage = `workflowctl - command-line client for the workflow HTTP API

Usage: workflowctl [--url URL] COMMAND [ARGS] [FLAGS]

The server URL comes from --url, else WORKFLOW_URL, else http://localhost:8080.
Every successful call prints one public API JSON object on stdout.

Commands (mutations print a receipt; add --wait to poll to the terminal operation):
  deploy FILE...                         publish a bundle (names are file base names)
  definitions list                       list published process keys [--limit N] [--cursor C]
  definitions versions PROCESS_KEY       list versions [--limit N] [--cursor C]
  definitions bpmn PROCESS_KEY VERSION   print one version's original BPMN source
  instances start PROCESS_KEY            [--variables JSON]
  instances list                         [--process-key K] [--version N] [--status S] [--limit N] [--cursor C]
  instances show INSTANCE_ID
  instances history INSTANCE_ID          [--limit N] [--cursor C]
  instances positions INSTANCE_ID        live positions at one committed revision
  instances edit INSTANCE_ID --expected-revision N [--set KEY=JSON]... [--unset KEY]...
  instances retry INSTANCE_ID --expected-revision N
  tasks list                             [--instance-id ID] [--element-id E] [--status S]
                                         [--sort createdAsc|createdDesc|dueAsc]
                                         [--due-from RFC3339] [--due-before RFC3339]
                                         [--has-due-at true|false] [--limit N] [--cursor C]
  tasks show TASK_ID
  tasks complete TASK_ID                 [--fields JSON]
  operations show OPERATION_ID | --key IDEMPOTENCY_KEY
  messages send --name NAME --correlation-key KEY [--variables JSON]

Command flags: --idempotency-key KEY (default: a fresh key per invocation), --wait.
JSON values are sent verbatim, so numbers keep their exact decimal text:
--set amount=125.10 sets a number, --set 'note="text"' sets a string.

Exit status: 0 success; 1 API error, FAILED operation or unconfirmed admission
(a failed --wait prints the operation on stdout, API error envelopes go to
stderr); 2 usage error.
`

type flagKind int

const (
	single flagKind = iota
	multi
	boolean
)

type command struct {
	positional string // "", "one", "two", "many" or "optional"
	flags      map[string]flagKind
	run        func(*invocation) int
}

type invocation struct {
	ctx            context.Context
	client         *apiclient.Client
	stdout, stderr io.Writer
	args           []string
	values         map[string][]string
}

func listFlags(extra ...string) map[string]flagKind {
	flags := map[string]flagKind{"limit": single, "cursor": single}
	for _, name := range extra {
		flags[name] = single
	}
	return flags
}

func commandFlags(extra map[string]flagKind) map[string]flagKind {
	flags := map[string]flagKind{"idempotency-key": single, "wait": boolean}
	for name, kind := range extra {
		flags[name] = kind
	}
	return flags
}

var commands = map[string]command{
	"deploy":               {"many", commandFlags(nil), deploy},
	"definitions list":     {"", listFlags(), listDefinitions},
	"definitions versions": {"one", listFlags(), definitionVersions},
	"definitions bpmn":     {"two", nil, definitionSource},
	"instances start":      {"one", commandFlags(map[string]flagKind{"variables": single}), startInstance},
	"instances list":       {"", listFlags("process-key", "version", "status"), listInstances},
	"instances show":       {"one", nil, showInstance},
	"instances history":    {"one", listFlags(), instanceHistory},
	"instances positions":  {"one", nil, instancePositions},
	"instances edit": {"one", commandFlags(map[string]flagKind{
		"expected-revision": single, "set": multi, "unset": multi,
	}), editVariables},
	"instances retry": {"one", commandFlags(map[string]flagKind{"expected-revision": single}), retryIncident},
	"tasks list": {"", listFlags(
		"instance-id", "element-id", "status", "sort", "due-from", "due-before", "has-due-at",
	), listTasks},
	"tasks show":      {"one", nil, showTask},
	"tasks complete":  {"one", commandFlags(map[string]flagKind{"fields": single}), completeTask},
	"operations show": {"optional", map[string]flagKind{"key": single}, showOperation},
	"messages send": {"", commandFlags(map[string]flagKind{
		"name": single, "correlation-key": single, "variables": single,
	}), sendMessage},
}

type usageError struct{ message string }

func (e usageError) Error() string { return e.message }

func usagef(format string, args ...any) error { return usageError{fmt.Sprintf(format, args...)} }

// Run executes one workflowctl invocation. args excludes the program name.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	return RunWithClient(ctx, args, stdout, stderr, getenv, nil)
}

// RunWithClient is Run with an explicit HTTP client (nil uses a default).
func RunWithClient(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string, httpClient *http.Client) int {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	baseURL := getenv("WORKFLOW_URL")
	rest := args
global:
	for len(rest) > 0 {
		switch arg := rest[0]; {
		case arg == "-h" || arg == "--help" || arg == "help":
			fmt.Fprint(stdout, usage)
			return exitOK
		case arg == "--url" && len(rest) > 1:
			baseURL, rest = rest[1], rest[2:]
		case strings.HasPrefix(arg, "--url="):
			baseURL, rest = strings.TrimPrefix(arg, "--url="), rest[1:]
		default:
			break global
		}
	}
	var name string
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		name, rest = rest[0], rest[1:]
		if _, known := commands[name]; !known && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			name, rest = name+" "+rest[0], rest[1:]
		}
	}
	spec, ok := commands[name]
	if !ok {
		if name == "" {
			fmt.Fprint(stderr, usage)
		} else {
			fmt.Fprintf(stderr, "workflowctl: unknown command %q\n\n%s", name, usage)
		}
		return exitUsage
	}
	positional, values, err := parseFlags(rest, spec.flags)
	if err == nil {
		err = checkPositional(spec.positional, positional)
	}
	if urls, ok := values["url"]; ok {
		baseURL = urls[len(urls)-1]
	}
	if err != nil {
		fmt.Fprintf(stderr, "workflowctl %s: %v\n", name, err)
		return exitUsage
	}
	if baseURL == "" {
		baseURL = apiclient.DefaultBaseURL
	}
	if parsed, err := url.Parse(baseURL); err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		fmt.Fprintf(stderr, "workflowctl: invalid server URL %q\n", baseURL)
		return exitUsage
	}
	return spec.run(&invocation{
		ctx:    ctx,
		client: &apiclient.Client{BaseURL: baseURL, HTTP: httpClient},
		stdout: stdout, stderr: stderr,
		args: positional, values: values,
	})
}

func parseFlags(args []string, allowed map[string]flagKind) ([]string, map[string][]string, error) {
	values := map[string][]string{}
	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "--") || arg == "--" {
			positional = append(positional, arg)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		kind, ok := allowed[name]
		if name == "url" {
			kind, ok = single, true
		}
		if !ok {
			return nil, nil, usagef("unknown flag --%s", name)
		}
		if kind == boolean {
			if hasValue {
				parsed, err := strconv.ParseBool(value)
				if err != nil {
					return nil, nil, usagef("--%s expects true or false", name)
				}
				value = strconv.FormatBool(parsed)
			} else {
				value = "true"
			}
		} else if !hasValue {
			if i+1 >= len(args) {
				return nil, nil, usagef("--%s needs a value", name)
			}
			i++
			value = args[i]
		}
		if kind != multi && len(values[name]) > 0 {
			return nil, nil, usagef("--%s given more than once", name)
		}
		values[name] = append(values[name], value)
	}
	return positional, values, nil
}

func checkPositional(want string, got []string) error {
	switch {
	case want == "" && len(got) > 0:
		return usagef("unexpected argument %q", got[0])
	case want == "one" && len(got) != 1:
		return usagef("expected exactly one argument, got %d", len(got))
	case want == "two" && len(got) != 2:
		return usagef("expected exactly two arguments, got %d", len(got))
	case want == "optional" && len(got) > 1:
		return usagef("expected at most one argument, got %d", len(got))
	case want == "many" && len(got) == 0:
		return usagef("expected at least one argument")
	}
	return nil
}

func (in *invocation) value(name string) string {
	if values := in.values[name]; len(values) > 0 {
		return values[0]
	}
	return ""
}

func (in *invocation) has(name string) bool { return len(in.values[name]) > 0 }

func (in *invocation) usage(err error) int {
	fmt.Fprintf(in.stderr, "workflowctl: %v\n", err)
	return exitUsage
}

// print writes one JSON document, indented without changing number text.
func (in *invocation) print(w io.Writer, data []byte) {
	var out bytes.Buffer
	if json.Indent(&out, data, "", "  ") != nil {
		out.Reset()
		out.Write(data)
	}
	out.WriteByte('\n')
	_, _ = w.Write(out.Bytes())
}

func (in *invocation) fail(err error) int {
	var apiErr *apiclient.Error
	var unconfirmed *apiclient.UnconfirmedError
	switch {
	case errors.As(err, &apiErr) && len(apiErr.Body) > 0:
		in.print(in.stderr, apiErr.Body)
	case errors.As(err, &unconfirmed):
		fmt.Fprintf(in.stderr, "workflowctl: %v\nRecover the receipt with: workflowctl operations show --key %s\n",
			err, unconfirmed.Key)
	default:
		fmt.Fprintf(in.stderr, "workflowctl: %v\n", err)
	}
	return exitFailure
}

func (in *invocation) read(path string, query url.Values) int {
	data, err := in.client.Get(in.ctx, path, query)
	if err != nil {
		return in.fail(err)
	}
	in.print(in.stdout, data)
	return exitOK
}

func (in *invocation) page(path string, query url.Values) int {
	if query == nil {
		query = url.Values{}
	}
	for _, name := range []string{"limit", "cursor"} {
		if in.has(name) {
			query.Set(name, in.value(name))
		}
	}
	return in.read(path, query)
}

// submit admits one command (one key per invocation) and optionally waits.
func (in *invocation) submit(path string, body any) int {
	payload, err := json.Marshal(body)
	if err != nil {
		return in.usage(err)
	}
	key := in.value("idempotency-key")
	if key == "" {
		key = apiclient.NewKey("workflowctl")
	}
	op, err := in.client.Command(in.ctx, path, key, payload)
	if err != nil {
		return in.fail(err)
	}
	if !in.has("wait") || in.value("wait") != "true" {
		in.print(in.stdout, op.Raw)
		return exitOK
	}
	op, err = in.client.Wait(in.ctx, op)
	if err != nil {
		fmt.Fprintf(in.stderr, "workflowctl: operation %s outcome not confirmed: %v\n", op.OperationID, err)
		in.print(in.stdout, op.Raw)
		return exitFailure
	}
	in.print(in.stdout, op.Raw)
	if op.Status != "SUCCEEDED" {
		return exitFailure
	}
	return exitOK
}

func jsonObject(name, text string) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace([]byte(text))
	if !json.Valid(trimmed) || len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, usagef("--%s must be a JSON object", name)
	}
	return json.RawMessage(trimmed), nil
}

func revision(in *invocation) (json.RawMessage, error) {
	text := in.value("expected-revision")
	if text == "" {
		return nil, usagef("--expected-revision is required")
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n < 0 {
		return nil, usagef("--expected-revision must be a non-negative integer")
	}
	return json.RawMessage(strconv.FormatInt(n, 10)), nil
}

func deploy(in *invocation) int {
	type file struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	files := make([]file, 0, len(in.args))
	for _, path := range in.args {
		data, err := os.ReadFile(path)
		if err != nil {
			return in.usage(err)
		}
		files = append(files, file{Name: filepath.Base(path), Content: string(data)})
	}
	return in.submit("/v1/deployments", map[string]any{"files": files})
}

func listDefinitions(in *invocation) int {
	return in.page("/v1/definitions", nil)
}

func definitionSource(in *invocation) int {
	return in.read(apiclient.Path("definitions", in.args[0], "versions", in.args[1], "bpmn"), nil)
}

func definitionVersions(in *invocation) int {
	return in.page(apiclient.Path("definitions", in.args[0], "versions"), nil)
}

func startInstance(in *invocation) int {
	body := struct {
		ProcessKey string          `json:"processKey"`
		Variables  json.RawMessage `json:"variables,omitempty"`
	}{ProcessKey: in.args[0]}
	if in.has("variables") {
		variables, err := jsonObject("variables", in.value("variables"))
		if err != nil {
			return in.usage(err)
		}
		body.Variables = variables
	}
	return in.submit("/v1/instances", body)
}

func listInstances(in *invocation) int {
	query := url.Values{}
	for flag, param := range map[string]string{"process-key": "processKey", "version": "version", "status": "status"} {
		if in.has(flag) {
			query.Set(param, in.value(flag))
		}
	}
	return in.page("/v1/instances", query)
}

func showInstance(in *invocation) int {
	return in.read(apiclient.Path("instances", in.args[0]), nil)
}

func instanceHistory(in *invocation) int {
	return in.page(apiclient.Path("instances", in.args[0], "history"), nil)
}

func instancePositions(in *invocation) int {
	return in.read(apiclient.Path("instances", in.args[0], "positions"), nil)
}

func editVariables(in *invocation) int {
	expected, err := revision(in)
	if err != nil {
		return in.usage(err)
	}
	set := map[string]json.RawMessage{}
	for _, assignment := range in.values["set"] {
		name, value, ok := strings.Cut(assignment, "=")
		value = strings.TrimSpace(value)
		if !ok || name == "" || !json.Valid([]byte(value)) {
			return in.usage(usagef("--set expects KEY=JSON, got %q", assignment))
		}
		if _, dup := set[name]; dup {
			return in.usage(usagef("--set %s given more than once", name))
		}
		set[name] = json.RawMessage(value)
	}
	unset := in.values["unset"]
	if unset == nil {
		unset = []string{}
	}
	return in.submit(apiclient.Path("instances", in.args[0], "variables"), struct {
		ExpectedRevision json.RawMessage            `json:"expectedRevision"`
		Set              map[string]json.RawMessage `json:"set"`
		Unset            []string                   `json:"unset"`
	}{expected, set, unset})
}

func retryIncident(in *invocation) int {
	expected, err := revision(in)
	if err != nil {
		return in.usage(err)
	}
	return in.submit(apiclient.Path("instances", in.args[0], "retry"), struct {
		ExpectedRevision json.RawMessage `json:"expectedRevision"`
	}{expected})
}

func listTasks(in *invocation) int {
	query := url.Values{}
	for flag, param := range map[string]string{
		"instance-id": "instanceId", "element-id": "elementId", "status": "status", "sort": "sort",
		"due-from": "dueFrom", "due-before": "dueBefore", "has-due-at": "hasDueAt",
	} {
		if in.has(flag) {
			query.Set(param, in.value(flag))
		}
	}
	return in.page("/v1/tasks", query)
}

func showTask(in *invocation) int {
	return in.read(apiclient.Path("tasks", in.args[0]), nil)
}

func completeTask(in *invocation) int {
	fields := json.RawMessage(`{}`)
	if in.has("fields") {
		var err error
		if fields, err = jsonObject("fields", in.value("fields")); err != nil {
			return in.usage(err)
		}
	}
	return in.submit(apiclient.Path("tasks", in.args[0], "complete"), struct {
		Fields json.RawMessage `json:"fields"`
	}{fields})
}

func showOperation(in *invocation) int {
	switch {
	case in.has("key") == (len(in.args) == 1):
		return in.usage(usagef("give either OPERATION_ID or --key IDEMPOTENCY_KEY"))
	case in.has("key"):
		return in.read(apiclient.Path("operations", "by-key", in.value("key")), nil)
	default:
		return in.read(apiclient.Path("operations", in.args[0]), nil)
	}
}

func sendMessage(in *invocation) int {
	if !in.has("name") || !in.has("correlation-key") {
		return in.usage(usagef("--name and --correlation-key are required"))
	}
	variables := json.RawMessage(`{}`)
	if in.has("variables") {
		var err error
		if variables, err = jsonObject("variables", in.value("variables")); err != nil {
			return in.usage(err)
		}
	}
	return in.submit("/v1/messages", struct {
		MessageName    string          `json:"messageName"`
		CorrelationKey string          `json:"correlationKey"`
		Variables      json.RawMessage `json:"variables"`
	}{in.value("name"), in.value("correlation-key"), variables})
}
