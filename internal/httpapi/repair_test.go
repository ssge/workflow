package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ssge/workflow/internal/application"
)

type repairFilter = application.InstanceFilter
type repairSummary = application.InstanceSummary
type repairEntry = application.JournalEntry

// Keep the R1 fakes compatible with the expanded application.Service.
func (*fakeService) ListInstances(context.Context, repairFilter, int, string) (application.Page[repairSummary], error) {
	return application.Page[repairSummary]{}, nil
}

func (*fakeService) GetInstanceHistory(context.Context, string, int, string) (application.Page[repairEntry], error) {
	return application.Page[repairEntry]{}, nil
}

type repairQueryService struct {
	fakeService
	list    func(repairFilter, int, string) (application.Page[repairSummary], error)
	history func(string, int, string) (application.Page[repairEntry], error)
}

func (s *repairQueryService) ListInstances(_ context.Context, filter repairFilter, limit int, cursor string) (application.Page[repairSummary], error) {
	return s.list(filter, limit, cursor)
}

func (s *repairQueryService) GetInstanceHistory(_ context.Context, id string, limit int, cursor string) (application.Page[repairEntry], error) {
	return s.history(id, limit, cursor)
}

func serveRepair(handler http.Handler, method, path, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	return response
}

func requireRepairJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	decode := func(raw []byte) any {
		var value any
		decoder := json.NewDecoder(strings.NewReader(string(raw)))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil {
			t.Fatalf("invalid JSON %s: %v", raw, err)
		}
		return value
	}
	if !reflect.DeepEqual(decode(got), decode([]byte(want))) {
		t.Fatalf("JSON = %s, want %s", got, want)
	}
}

func requireRepairHTTPError(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var body struct {
		Error application.Failure `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != status || body.Error.Code != code || body.Error.Message == "" {
		t.Fatalf("response = %d %s, want %d with error %s", response.Code, response.Body, status, code)
	}
}

func TestRepairHTTPAdmissionAndBrokerParity(t *testing.T) {
	for _, tc := range []struct{ route, kind, body string }{
		{"variables", "EditVariables", `{"expectedRevision":7,"set":{"amount":42,"keepNull":null},"unset":["old"]}`},
		{"retry", "RetryIncident", `{"expectedRevision":7}`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			service := &fakeService{}
			handler := NewHandler(service)
			// The ID is opaque and slash is encoded as part of one path segment.
			const pathID, id, key = "i%2F7", "i/7", "repair-7"
			path := "/v1/instances/" + pathID + "/" + tc.route
			response := serveRepair(handler, http.MethodPost, path, key, tc.body)
			if response.Code != http.StatusAccepted || response.Header().Get("Location") != "/v1/operations/op-7" {
				t.Fatalf("accepted response = %d %s, Location=%q", response.Code, response.Body, response.Header().Get("Location"))
			}
			requireRepairJSON(t, response.Body.Bytes(), `{"operationId":"op-7","status":"PENDING"}`)
			checkAccepted := func() {
				t.Helper()
				cmd := service.command
				if service.key != key || string(cmd.Kind) != tc.kind || !reflect.DeepEqual(cmd.Target, map[string]string{"instanceId": id}) {
					t.Fatalf("admitted key=%q command=%+v", service.key, cmd)
				}
				requireRepairJSON(t, cmd.Payload, tc.body)
			}
			checkAccepted()

			*service = fakeService{}
			broker := &Handler{service: service}
			envelope := func(target string) []byte {
				return fmt.Appendf(nil, `{"schemaVersion":1,"key":%q,"kind":%q,"target":%s,"payload":%s}`, key, tc.kind, target, tc.body)
			}
			if got := broker.Receive(context.Background(), envelope(`{"instanceId":"i/7"}`)); got != (DeliveryResult{Action: Ack, OperationID: "op-7"}) {
				t.Fatalf("broker delivery = %+v, want acknowledgement of op-7", got)
			}
			checkAccepted()

			*service = fakeService{}
			if got := broker.Receive(context.Background(), envelope(`{"instanceId":"i/7","taskId":"t"}`)); got.Action != Reject || got.Code != "INVALID_ENVELOPE" || service.key != "" {
				t.Fatalf("broker admitted an invalid target: delivery=%+v command=%+v", got, service.command)
			}

			service.acceptErr = &application.Error{Status: http.StatusConflict, Failure: application.Failure{Code: "IDEMPOTENCY_CONFLICT", Message: "already used"}}
			requireRepairHTTPError(t, serveRepair(handler, http.MethodPost, path, key, tc.body), http.StatusConflict, "IDEMPOTENCY_CONFLICT")
		})
	}
}

func TestRepairHTTPRejectsInvalidCommands(t *testing.T) {
	for _, tc := range []struct{ name, route, key, body string }{
		{"overlap", "variables", "k", `{"expectedRevision":1,"set":{"a":null},"unset":["a"]}`},
		{"duplicate unset", "variables", "k", `{"expectedRevision":1,"set":{},"unset":["a","a"]}`},
		{"empty patch", "variables", "k", `{"expectedRevision":1,"set":{},"unset":[]}`},
		{"missing patch", "variables", "k", `{"expectedRevision":1}`},
		{"unknown edit field", "variables", "k", `{"expectedRevision":1,"set":{"a":2},"unset":[],"extra":true}`},
		{"missing edit revision", "variables", "k", `{"set":{"a":2},"unset":[]}`},
		{"zero edit revision", "variables", "k", `{"expectedRevision":0,"set":{"a":2},"unset":[]}`},
		{"negative edit revision", "variables", "k", `{"expectedRevision":-1,"set":{"a":2},"unset":[]}`},
		{"fractional edit revision", "variables", "k", `{"expectedRevision":1.5,"set":{"a":2},"unset":[]}`},
		{"null edit revision", "variables", "k", `{"expectedRevision":null,"set":{"a":2},"unset":[]}`},
		{"string edit revision", "variables", "k", `{"expectedRevision":"1","set":{"a":2},"unset":[]}`},
		{"non-object set", "variables", "k", `{"expectedRevision":1,"set":[],"unset":["a"]}`},
		{"non-array unset", "variables", "k", `{"expectedRevision":1,"set":{"a":1},"unset":{}}`},
		{"non-string unset name", "variables", "k", `{"expectedRevision":1,"set":{},"unset":[null]}`},
		{"duplicate nested key", "variables", "k", `{"expectedRevision":1,"set":{"a":{"x":1,"x":2}},"unset":[]}`},
		{"out of profile variable", "variables", "k", `{"expectedRevision":1,"set":{"a":1.12345678901234567890123456789012345},"unset":[]}`},
		{"no edit key", "variables", "", `{"expectedRevision":1,"set":{"a":2},"unset":[]}`},
		{"no retry key", "retry", "", `{"expectedRevision":1}`},
		{"invalid retry key", "retry", "has space", `{"expectedRevision":1}`},
		{"missing retry revision", "retry", "k", `{}`},
		{"zero retry revision", "retry", "k", `{"expectedRevision":0}`},
		{"fractional retry revision", "retry", "k", `{"expectedRevision":1.5}`},
		{"null retry revision", "retry", "k", `{"expectedRevision":null}`},
		{"unknown retry field", "retry", "k", `{"expectedRevision":1,"extra":true}`},
		{"duplicate retry revision", "retry", "k", `{"expectedRevision":1,"expectedRevision":2}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &fakeService{}
			r := serveRepair(NewHandler(service), http.MethodPost, "/v1/instances/i-7/"+tc.route, tc.key, tc.body)
			requireRepairHTTPError(t, r, http.StatusBadRequest, "INVALID_REQUEST")
			if service.key != "" || service.command.Kind != "" {
				t.Fatalf("invalid command reached admission: %+v", service.command)
			}
		})
	}
}

func TestRepairHTTPInstanceListShape(t *testing.T) {
	service := &repairQueryService{}
	handler := NewHandler(service)
	service.list = func(filter repairFilter, limit int, cursor string) (application.Page[repairSummary], error) {
		if filter != (repairFilter{}) || limit != 50 || cursor != "" {
			t.Fatalf("omitted list params = %+v, %d, %q", filter, limit, cursor)
		}
		return application.Page[repairSummary]{}, nil
	}
	r := serveRepair(handler, http.MethodGet, "/v1/instances", "", "")
	if r.Code != http.StatusOK {
		t.Fatalf("list response = %d %s", r.Code, r.Body)
	}
	requireRepairJSON(t, r.Body.Bytes(), `{"items":[],"nextCursor":null}`)

	service.list = func(filter repairFilter, limit int, cursor string) (application.Page[repairSummary], error) {
		if filter != (repairFilter{ProcessKey: "P+Q", Version: 2, Status: "INCIDENT"}) || limit != 200 || cursor != "incoming" {
			t.Fatalf("explicit list params = %+v, %d, %q", filter, limit, cursor)
		}
		next := "outgoing"
		return application.Page[repairSummary]{Items: []repairSummary{{
			InstanceID: "i-7", ProcessKey: "P+Q", Version: 2, Status: "INCIDENT", Revision: 7,
			CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		}}, NextCursor: &next}, nil
	}
	r = serveRepair(handler, http.MethodGet, "/v1/instances?processKey=P%2BQ&version=2&status=INCIDENT&limit=200&cursor=incoming", "", "")
	if r.Code != http.StatusOK {
		t.Fatalf("filtered list response = %d %s", r.Code, r.Body)
	}
	requireRepairJSON(t, r.Body.Bytes(), `{"items":[{"instanceId":"i-7","processKey":"P+Q","version":2,"status":"INCIDENT","revision":7,"createdAt":"2026-01-02T03:04:05Z","endedAt":null}],"nextCursor":"outgoing"}`)
}

func TestRepairHTTPHistoryShapeAndMissingInstance(t *testing.T) {
	service := &repairQueryService{}
	handler := NewHandler(service)
	service.history = func(id string, limit int, cursor string) (application.Page[repairEntry], error) {
		if id != "i/7" || limit != 1 || cursor != "incoming" {
			t.Fatalf("explicit history params = %q, %d, %q", id, limit, cursor)
		}
		element, next := "add", "outgoing"
		return application.Page[repairEntry]{Items: []repairEntry{{
			InstanceID: id, Revision: 2, Kind: "STEP", ElementID: &element, At: "2026-01-02T03:04:05Z",
			FromVersion: nil, ToVersion: nil,
		}}, NextCursor: &next}, nil
	}
	r := serveRepair(handler, http.MethodGet, "/v1/instances/i%2F7/history?limit=1&cursor=incoming", "", "")
	if r.Code != http.StatusOK {
		t.Fatalf("history response = %d %s", r.Code, r.Body)
	}
	requireRepairJSON(t, r.Body.Bytes(), `{"items":[{"instanceId":"i/7","revision":2,"kind":"STEP","elementId":"add","at":"2026-01-02T03:04:05Z"}],"nextCursor":"outgoing"}`)

	service.history = func(id string, limit int, cursor string) (application.Page[repairEntry], error) {
		if id != "missing" || limit != 50 || cursor != "" {
			t.Fatalf("default history params = %q, %d, %q", id, limit, cursor)
		}
		return application.Page[repairEntry]{}, &application.Error{Status: http.StatusNotFound, Failure: application.Failure{Code: "NOT_FOUND", Message: "instance not found"}}
	}
	requireRepairHTTPError(t, serveRepair(handler, http.MethodGet, "/v1/instances/missing/history", "", ""), http.StatusNotFound, "NOT_FOUND")
}

func TestRepairHTTPRejectsInvalidQueries(t *testing.T) {
	const list = "/v1/instances"
	const history = "/v1/instances/i-7/history"
	for _, tc := range []struct {
		path    string
		queries []string
	}{
		{list, []string{"extra=x", "processKey=", "processKey=p&processKey=q", "status=", "status=running", "status=OPEN", "version=", "version=0", "version=-1", "version=1.5", "version=9223372036854775808"}},
		{history, []string{"status=RUNNING", "version=1"}},
		{list, []string{"limit=", "limit=0", "limit=201", "limit=1.5", "limit=1&limit=2", "cursor=%ZZ", "cursor=a&cursor=b"}},
		{history, []string{"limit=", "limit=0", "limit=201", "limit=1&limit=2", "cursor=%ZZ", "cursor=a&cursor=b"}},
	} {
		for _, query := range tc.queries {
			t.Run(tc.path+"?"+query, func(t *testing.T) {
				service := &repairQueryService{
					list: func(repairFilter, int, string) (application.Page[repairSummary], error) {
						t.Fatal("malformed query reached ListInstances")
						return application.Page[repairSummary]{}, nil
					},
					history: func(string, int, string) (application.Page[repairEntry], error) {
						t.Fatal("malformed query reached GetInstanceHistory")
						return application.Page[repairEntry]{}, nil
					},
				}
				r := serveRepair(NewHandler(service), http.MethodGet, tc.path+"?"+query, "", "")
				requireRepairHTTPError(t, r, http.StatusBadRequest, "INVALID_REQUEST")
			})
		}
	}

	// Cursor contents are opaque to the route; preserve the service's error
	// when it discovers that they are invalid for the selected filters.
	service := &repairQueryService{
		list: func(filter repairFilter, limit int, cursor string) (application.Page[repairSummary], error) {
			if filter.Status != "RUNNING" || cursor != "different-filter" {
				t.Fatalf("list params = %+v, %d, %q", filter, limit, cursor)
			}
			return application.Page[repairSummary]{}, &application.Error{Status: http.StatusBadRequest, Failure: application.Failure{Code: "INVALID_REQUEST", Message: "cursor does not match filters"}}
		},
	}
	r := serveRepair(NewHandler(service), http.MethodGet, list+"?status=RUNNING&cursor=different-filter", "", "")
	requireRepairHTTPError(t, r, http.StatusBadRequest, "INVALID_REQUEST")
}
