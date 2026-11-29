package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	r1 "github.com/ssge/workflow/acceptance/release1"
	"github.com/ssge/workflow/db"
	"github.com/ssge/workflow/internal/clock"
	"github.com/ssge/workflow/internal/engine"
	"github.com/ssge/workflow/internal/httpapi"
)

const (
	l2cReview   = "CatalogReview"
	l2cParallel = "ParallelReview"
	l2cOriginal = "Original review"
	l2cRenamed  = "Renamed review"
)

var l2cEmptyForm = r1.File{Name: "empty.form", Content: `{"id":"form","type":"default","schemaVersion":19,"components":[]}`}

type l2cHTTP struct {
	l2HTTP
	clock  *clock.Fake
	runner *engine.Runner
}

// Real HTTP handler, runner and migrated database. Drive the runner explicitly
// to keep timestamp ties exact and observe committed snapshots between steps.
func l2cBackends(t *testing.T, run func(*testing.T, l2cHTTP)) {
	t.Helper()
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			database, err := db.Open(backend, l2Connection(t, backend))
			if err != nil {
				t.Fatal(err)
			}
			pool, err := database.DB()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := pool.Close(); err != nil {
					t.Error(err)
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			t.Cleanup(cancel)
			if err := db.Migrate(ctx, database); err != nil {
				t.Fatal(err)
			}
			c := clock.NewFake(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
			e := engine.New(db.NewRuntimeStore(database, func() int64 { return c.Now().UnixMilli() }), c)
			runner, err := e.NewRunner("l2c", 30*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(routes(httpapi.NewHandler(e)))
			t.Cleanup(server.Close)
			run(t, l2cHTTP{l2HTTP{ctx, server.URL, server.Client()}, c, runner})
		})
	}
}

func (h l2cHTTP) step(t *testing.T) bool {
	t.Helper()
	worked, err := h.runner.RunOnce(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	return worked
}

func (h l2cHTTP) drain(t *testing.T) {
	t.Helper()
	for range 30 {
		if !h.step(t) {
			return
		}
	}
	t.Fatal("fixture did not reach a stable state")
}

// With the fixture quiescent, the admitted command is the only eligible work.
func (h l2cHTTP) apply(t *testing.T, path string, body any) l2Op {
	t.Helper()
	data, _ := h.request(t, http.MethodPost, path, l2Key(), body, http.StatusAccepted)
	var receipt, done l2Op
	l2Decode(t, data, &receipt)
	if receipt.OperationID == "" || !h.step(t) {
		t.Fatalf("no command to apply at %s: %s", path, data)
	}
	h.get(t, "/v1/operations/"+url.PathEscape(receipt.OperationID), &done)
	return l2Succeeded(t, done)
}

func (h l2cHTTP) deploy(t *testing.T, key string, version int, files ...r1.File) {
	t.Helper()
	op := h.apply(t, "/v1/deployments", map[string]any{"files": files})
	if op.Result.ProcessKey != key || op.Result.Version != version {
		t.Fatalf("publication = %+v, want %s v%d", op.Result, key, version)
	}
}

func (h l2cHTTP) startAtWait(t *testing.T, key string, vars map[string]any) string {
	t.Helper()
	if vars == nil {
		vars = map[string]any{}
	}
	op := h.apply(t, "/v1/instances", map[string]any{"processKey": key, "variables": vars})
	if op.Result.InstanceID == "" {
		t.Fatalf("start returned no instance ID: %+v", op.Result)
	}
	h.drain(t)
	return op.Result.InstanceID
}

func (h l2cHTTP) complete(t *testing.T, taskID string) {
	t.Helper()
	h.apply(t, "/v1/tasks/"+url.PathEscape(taskID)+"/complete", json.RawMessage(`{"fields":{}}`))
}

func l2cFixture(t *testing.T, dir, file string) r1.File {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", dir, file))
	if err != nil {
		t.Fatal(err)
	}
	return r1.File{Name: file, Content: string(data)}
}

func l2cVersions(key string) string { return "/v1/definitions/" + url.PathEscape(key) + "/versions" }

func l2cQuery(path string, params url.Values) string {
	if len(params) == 0 {
		return path
	}
	return path + "?" + params.Encode()
}

func l2cError(t *testing.T, h l2HTTP, path string, status int, code string) {
	t.Helper()
	data, _ := h.request(t, http.MethodGet, path, "", nil, status)
	var envelope struct{ Error l2Failure }
	l2Decode(t, data, &envelope)
	if envelope.Error.Code != code {
		t.Fatalf("GET %s: got %s, want error %s", path, data, code)
	}
}

func l2cNullableString(t *testing.T, field string, got json.RawMessage, want string) {
	t.Helper()
	if want == "" {
		if string(got) != "null" {
			t.Fatalf("%s = %s, want explicit null", field, got)
		}
		return
	}
	var value string
	l2Decode(t, got, &value)
	if value != want {
		t.Fatalf("%s = %q, want %q", field, value, want)
	}
}

type l2cPage[T any] struct {
	Items      []T
	NextCursor json.RawMessage
}

func (p l2cPage[T]) cursor(t *testing.T) string {
	t.Helper()
	if string(p.NextCursor) == "null" {
		return ""
	}
	var cursor string
	l2Decode(t, p.NextCursor, &cursor)
	if cursor == "" {
		t.Fatal("nextCursor must be null or a non-empty string")
	}
	return cursor
}

func l2cReadPages[T any](t *testing.T, h l2HTTP, path string, query url.Values, limit, total int) []T {
	t.Helper()
	query.Set("limit", strconv.Itoa(limit))
	var items []T
	for range total + 1 {
		var page l2cPage[T]
		h.get(t, l2cQuery(path, query), &page)
		if page.Items == nil || len(page.Items) > limit {
			t.Fatalf("GET %s: items should be an array of at most %d rows: %+v", path, limit, page.Items)
		}
		items = append(items, page.Items...)
		if cursor := page.cursor(t); cursor != "" {
			if len(page.Items) == 0 || len(items) >= total {
				t.Fatalf("GET %s: unexpected continuation after %d rows: %+v", path, len(items), items)
			}
			query.Set("cursor", cursor)
		} else {
			if len(items) != total {
				t.Fatalf("GET %s: got %d rows, want %d: %+v", path, len(items), total, items)
			}
			return items
		}
	}
	t.Fatalf("GET %s: pagination did not end", path)
	return nil
}

type l2cDefinition struct {
	ProcessKey     string
	ProcessName    json.RawMessage
	CurrentVersion int
	PublishedAt    time.Time
}

type l2cVersion struct {
	ProcessKey           string
	Version              int
	Label                string
	CreatedAt            time.Time
	RunningInstanceCount *int
}

func TestL2cCatalogAPI(t *testing.T) {
	l2cBackends(t, func(t *testing.T, h l2cHTTP) {
		v1 := l2cFixture(t, "positions", "timed.bpmn")
		h.deploy(t, l2cReview, 1, v1, l2cEmptyForm)
		running := h.startAtWait(t, l2cReview, map[string]any{"amount": 2})
		if in := h.instance(t, running); in.Status != "RUNNING" || in.Version != 1 {
			t.Fatalf("running fixture instance: %+v", in)
		}
		for _, tc := range []struct {
			amount any
			status string
		}{{"not a number", "INCIDENT"}, {2, "COMPLETED"}} {
			id := h.startAtWait(t, l2cReview, map[string]any{"amount": tc.amount})
			h.complete(t, h.openTask(t, id))
			h.drain(t)
			if in := h.instance(t, id); in.Status != tc.status || in.Version != 1 {
				t.Fatalf("fixture instance = %+v, want %s on v1", in, tc.status)
			}
		}
		h.clock.Advance(time.Minute)
		v2 := r1.File{Name: "renamed.bpmn", Content: strings.Replace(v1.Content, l2cOriginal, l2cRenamed, 1)}
		h.deploy(t, l2cReview, 2, v2, l2cEmptyForm)

		// Publish lowercase before uppercase: ordering is neither insertion nor case-folded.
		parallel := l2cFixture(t, "positions", "parallel.bpmn")
		for _, tc := range []struct{ key, nameAttribute string }{{"aNeverStarted", ` name="   "`}, {"ZNeverStarted", ""}, {"OtherReview", ""}} {
			source := strings.Replace(parallel.Content, `id="ParallelReview"`, `id="`+tc.key+`"`+tc.nameAttribute, 1)
			h.deploy(t, tc.key, 1, r1.File{Name: parallel.Name, Content: source}, l2cEmptyForm)
		}
		h.startAtWait(t, "OtherReview", nil)

		t.Run("catalog", func(t *testing.T) {
			keys := []string{l2cReview, "OtherReview", "ZNeverStarted", "aNeverStarted"}
			items := l2cReadPages[l2cDefinition](t, h.l2HTTP, "/v1/definitions", url.Values{}, 1, len(keys))
			for i, item := range items {
				wantName, wantHead := "", 1
				if keys[i] == l2cReview {
					wantName, wantHead = l2cRenamed, 2
				}
				if item.ProcessKey != keys[i] || item.CurrentVersion != wantHead {
					t.Fatalf("catalog row %d = %+v, want %s v%d", i, item, keys[i], wantHead)
				}
				l2cNullableString(t, item.ProcessKey+" processName", item.ProcessName, wantName)
				var versions l2Page[l2cVersion]
				h.get(t, l2cVersions(item.ProcessKey), &versions)
				if len(versions.Items) != wantHead {
					t.Fatalf("versions for %s: %+v", item.ProcessKey, versions.Items)
				}
				head := versions.Items[len(versions.Items)-1]
				if head.Label != "CURRENT" || head.Version != item.CurrentVersion || item.PublishedAt.IsZero() || !item.PublishedAt.Equal(head.CreatedAt) {
					t.Fatalf("catalog row %+v does not match version head %+v", item, head)
				}
			}
		})
		t.Run("counts", func(t *testing.T) {
			versions := l2cReadPages[l2cVersion](t, h.l2HTTP, l2cVersions(l2cReview), url.Values{}, 1, 2)
			for i, want := range []int{1, 0} {
				row := versions[i]
				if row.ProcessKey != l2cReview || row.Version != i+1 || row.RunningInstanceCount == nil || *row.RunningInstanceCount != want {
					t.Fatalf("version row %d = %+v (runningInstanceCount %s), want %d running on %s v%d", i, row, l2JSON(t, row.RunningInstanceCount), want, l2cReview, i+1)
				}
			}
		})
		t.Run("immutable_source", func(t *testing.T) {
			for i, file := range []r1.File{v1, v2} {
				version := i + 1
				var got struct {
					ProcessKey, FileName, BPMNXML string
					Version                       int
				}
				h.get(t, l2cVersions(l2cReview)+"/"+strconv.Itoa(version)+"/bpmn", &got)
				if got.ProcessKey != l2cReview || got.Version != version || got.FileName != file.Name || got.BPMNXML != file.Content {
					t.Fatalf("expected immutable source %s v%d (%s), got %s v%d (%s):\n%q", l2cReview, version, file.Name, got.ProcessKey, got.Version, got.FileName, got.BPMNXML)
				}
			}
		})
		t.Run("bad_requests", func(t *testing.T) {
			for _, path := range []string{"/v1/definitions?cursor=%21", "/v1/definitions?limit=0", "/v1/definitions?limit=201", "/v1/definitions?limit=NaN", l2cVersions(l2cReview) + "/0/bpmn", l2cVersions(l2cReview) + "/-1/bpmn", l2cVersions(l2cReview) + "/1.5/bpmn"} {
				l2cError(t, h.l2HTTP, path, http.StatusBadRequest, "INVALID_REQUEST")
			}
			for _, path := range []string{l2cVersions("unknown") + "/1/bpmn", l2cVersions(l2cReview) + "/999/bpmn"} {
				l2cError(t, h.l2HTTP, path, http.StatusNotFound, "NOT_FOUND")
			}
		})
	})
}

type l2cPosition struct {
	ElementID string
	State     string
	Count     int
}

func l2cCheckPositions(t *testing.T, h l2HTTP, id, key string, version int, status, incidentElement string, want ...l2cPosition) {
	t.Helper()
	instance := h.instance(t, id)
	if instance.ProcessKey != key || instance.Version != version || instance.Status != status || instance.Revision < 1 {
		t.Fatalf("expected instance %s on %s v%d in %s, got %+v", id, key, version, status, instance)
	}
	path := "/v1/instances/" + url.PathEscape(id) + "/positions"
	data, _ := h.request(t, http.MethodGet, path, "", nil, http.StatusOK)
	var snapshot struct {
		InstanceID, ProcessKey, Status string
		Version, Revision              int
		IncidentElementID              json.RawMessage
		Positions                      []l2cPosition
	}
	l2Decode(t, data, &snapshot)
	if snapshot.InstanceID != id || snapshot.ProcessKey != key || snapshot.Version != version ||
		snapshot.Status != status || snapshot.Revision != instance.Revision {
		t.Fatalf("positions must describe %s on %s v%d in %s at r%d: %s", id, key, version, status, instance.Revision, data)
	}
	l2cNullableString(t, "incidentElementId", snapshot.IncidentElementID, incidentElement)
	if snapshot.Positions == nil || !slices.Equal(snapshot.Positions, want) {
		t.Fatalf("ordered positions for %s: got %s, want %+v", id, data, want)
	}
	var response map[string]any
	l2Decode(t, data, &response)
	l2cCheckPositionPrivacy(t, response)
}

func l2cCheckPositionPrivacy(t *testing.T, value any) {
	t.Helper()
	switch value := value.(type) {
	case map[string]any:
		for k, field := range value {
			switch strings.ToLower(k) {
			case "workid", "workids", "variables", "correlationkey", "correlationkeys":
				t.Errorf("positions must not expose %s", k)
			}
			l2cCheckPositionPrivacy(t, field)
		}
	case []any:
		for _, field := range value {
			l2cCheckPositionPrivacy(t, field)
		}
	}
}

func TestL2cPositions(t *testing.T) {
	l2cBackends(t, func(t *testing.T, h l2cHTTP) {
		t.Run("task_timer_and_pin", func(t *testing.T) {
			timed := l2cFixture(t, "positions", "timed.bpmn")
			h.deploy(t, l2cReview, 1, timed, l2cEmptyForm)
			id := h.startAtWait(t, l2cReview, map[string]any{"amount": 2})
			taskID := h.openTask(t, id)
			var task l2cTask
			h.get(t, "/v1/tasks/"+url.PathEscape(taskID), &task)
			if task.DueAt == nil || !task.DueAt.After(h.clock.Now()) {
				t.Fatalf("test requires a future boundary deadline: %+v", task)
			}
			v2 := r1.File{Name: timed.Name, Content: strings.ReplaceAll(timed.Content, `"review"`, `"reviewV2"`)}
			h.deploy(t, l2cReview, 2, v2, l2cEmptyForm)
			l2cCheckPositions(t, h.l2HTTP, id, l2cReview, 1, "RUNNING", "", l2cPosition{"review", "WAIT_TASK", 1})
		})
		t.Run("parallel_and_completion", func(t *testing.T) {
			h.deploy(t, l2cParallel, 1, l2cFixture(t, "positions", "parallel.bpmn"), l2cEmptyForm)
			id := h.startAtWait(t, l2cParallel, nil)
			tasks := l2cTasksByElement(t, h.l2HTTP, id)
			if len(tasks) != 2 || tasks["aTask"].TaskID == "" || tasks["review"].TaskID == "" {
				t.Fatalf("parallel fixture should open two tasks: %+v", tasks)
			}
			h.complete(t, tasks["aTask"].TaskID)
			h.drain(t)
			t.Run("parked_join_and_open_task", func(t *testing.T) {
				l2cCheckPositions(t, h.l2HTTP, id, l2cParallel, 1, "RUNNING", "",
					l2cPosition{"join", "WAIT_JOIN", 1}, l2cPosition{"review", "WAIT_TASK", 1})
			})

			// Pause after the command commits: the second token is ready at the
			// same element, but has not yet been recorded as a join arrival.
			h.complete(t, tasks["review"].TaskID)
			t.Run("state_order_at_same_element", func(t *testing.T) {
				l2cCheckPositions(t, h.l2HTTP, id, l2cParallel, 1, "RUNNING", "",
					l2cPosition{"join", "WAIT_JOIN", 1}, l2cPosition{"join", "READY", 1})
			})
			h.drain(t)
			t.Run("completed_has_no_positions", func(t *testing.T) {
				l2cCheckPositions(t, h.l2HTTP, id, l2cParallel, 1, "COMPLETED", "")
			})
		})
		t.Run("message_and_frozen_incident", func(t *testing.T) {
			h.deploy(t, "correlation", 1, l2cFixture(t, "correlation", "freeze.bpmn"), l2cEmptyForm)
			id := h.startAtWait(t, "correlation", map[string]any{"orderId": "42", "amount": "not a number"})
			t.Run("message_wait", func(t *testing.T) {
				l2cCheckPositions(t, h.l2HTTP, id, "correlation", 1, "RUNNING", "",
					l2cPosition{"catch", "WAIT_MESSAGE", 1}, l2cPosition{"gate", "WAIT_TASK", 1})
			})
			h.complete(t, h.openTask(t, id))
			frozen := []l2cPosition{{"add", "READY", 1}, {"catch", "WAIT_MESSAGE", 1}}
			t.Run("before_incident", func(t *testing.T) {
				l2cCheckPositions(t, h.l2HTTP, id, "correlation", 1, "RUNNING", "", frozen...)
			})
			h.drain(t)
			t.Run("frozen_incident", func(t *testing.T) {
				l2cCheckPositions(t, h.l2HTTP, id, "correlation", 1, "INCIDENT", "add", frozen...)
			})
		})
		t.Run("unknown_instance", func(t *testing.T) {
			l2cError(t, h.l2HTTP, "/v1/instances/unknown/positions", http.StatusNotFound, "NOT_FOUND")
		})
	})
}

type l2cTask struct {
	TaskID, InstanceID, ElementID, ProcessKey string
	ProcessName                               json.RawMessage
	Version                                   int
	CreatedAt                                 time.Time
	DueAt                                     *time.Time
}

func l2cTasksByElement(t *testing.T, h l2HTTP, id string) map[string]l2cTask {
	t.Helper()
	var page l2Page[l2cTask]
	h.get(t, l2cQuery("/v1/tasks", url.Values{"instanceId": {id}}), &page)
	out := make(map[string]l2cTask, len(page.Items))
	for _, task := range page.Items {
		if task.TaskID == "" || task.InstanceID != id || task.ElementID == "" || out[task.ElementID].TaskID != "" {
			t.Fatalf("unexpected open tasks for %s: %+v", id, page.Items)
		}
		out[task.ElementID] = task
	}
	return out
}

func TestL2cTaskInbox(t *testing.T) {
	l2cBackends(t, func(t *testing.T, h l2cHTTP) {
		oldTime := h.clock.Now()
		timed := l2cFixture(t, "positions", "timed.bpmn")
		h.deploy(t, l2cReview, 1, timed, l2cEmptyForm)
		oldA := h.startAtWait(t, l2cReview, nil)
		oldB := h.startAtWait(t, l2cReview, nil)
		h.clock.Advance(5 * time.Minute)
		newTime := h.clock.Now()
		timed.Content = strings.NewReplacer(l2cOriginal, l2cRenamed, "PT3600S", "PT60S").Replace(timed.Content)
		h.deploy(t, l2cReview, 2, timed, l2cEmptyForm)
		newID := h.startAtWait(t, l2cReview, nil)
		h.clock.Advance(time.Second)
		undatedTime := h.clock.Now()
		h.deploy(t, l2cParallel, 1, l2cFixture(t, "positions", "parallel.bpmn"), l2cEmptyForm)
		undatedID := h.startAtWait(t, l2cParallel, nil)
		late, early := oldTime.Add(time.Hour), newTime.Add(time.Minute)

		// Capture only the opaque IDs and verify the deadline/creation ties
		// before deriving any expected order from those IDs.
		fixtures := []struct {
			instanceID, elementID, key, name string
			version                          int
			created, due                     time.Time
		}{
			{oldA, "review", l2cReview, l2cOriginal, 1, oldTime, late},
			{oldB, "review", l2cReview, l2cOriginal, 1, oldTime, late},
			{newID, "review", l2cReview, l2cRenamed, 2, newTime, early},
			{undatedID, "aTask", l2cParallel, "", 1, undatedTime, time.Time{}},
			{undatedID, "review", l2cParallel, "", 1, undatedTime, time.Time{}},
		}
		summaries := make([]l2cTask, 0, len(fixtures))
		for _, f := range fixtures {
			task := l2cTasksByElement(t, h.l2HTTP, f.instanceID)[f.elementID]
			if task.TaskID == "" || !task.CreatedAt.Equal(f.created) ||
				(f.due.IsZero() && task.DueAt != nil) || (!f.due.IsZero() && (task.DueAt == nil || !task.DueAt.Equal(f.due))) {
				t.Fatalf("unexpected inbox fixture task: %+v for %+v", task, f)
			}
			summaries = append(summaries, task)
		}
		t.Run("pinned_names", func(t *testing.T) {
			for i, f := range fixtures {
				summary := summaries[i]
				var detail l2cTask
				h.get(t, "/v1/tasks/"+url.PathEscape(summary.TaskID), &detail)
				for _, task := range []l2cTask{summary, detail} {
					if task.TaskID != summary.TaskID || task.InstanceID != f.instanceID || task.ProcessKey != f.key || task.Version != f.version {
						t.Fatalf("unexpected pinned task metadata: %+v for %+v", task, f)
					}
					l2cNullableString(t, task.TaskID+" processName", task.ProcessName, f.name)
				}
			}
		})

		older := []string{summaries[0].TaskID, summaries[1].TaskID}
		undated := []string{summaries[3].TaskID, summaries[4].TaskID}
		slices.Sort(older)
		slices.Sort(undated)
		newer := summaries[2].TaskID
		createdAsc := slices.Concat(older, []string{newer}, undated)
		createdDesc := slices.Concat(undated, []string{newer}, older)
		dated := slices.Concat([]string{newer}, older)
		dueAsc := slices.Concat(dated, undated)
		checkTasks := func(t *testing.T, query url.Values, limit int, want []string) {
			t.Helper()
			items := l2cReadPages[l2cTask](t, h.l2HTTP, "/v1/tasks", query, limit, len(want))
			var ids []string
			for _, item := range items {
				ids = append(ids, item.TaskID)
			}
			if !slices.Equal(ids, want) {
				t.Fatalf("task IDs = %v, want %v", ids, want)
			}
		}
		earlierBound, laterBound := early.Format(time.RFC3339), late.Format(time.RFC3339)
		for _, tc := range []struct {
			name  string
			query url.Values
			limit int
			want  []string
		}{
			{"default_sort", url.Values{}, 2, createdAsc},
			{"created_asc", url.Values{"sort": {"createdAsc"}}, 1, createdAsc},
			{"created_desc", url.Values{"sort": {"createdDesc"}}, 1, createdDesc},
			{"due_asc", url.Values{"sort": {"dueAsc"}}, 1, dueAsc},
			{"exact_element", url.Values{"elementId": {"review"}}, 1, slices.Concat(older, []string{newer, summaries[4].TaskID})},
			{"element_case_matters", url.Values{"elementId": {"Review"}}, 2, nil},
			{"exact_instance", url.Values{"instanceId": {undatedID}}, 1, undated},
			{"instance_prefix_does_not_match", url.Values{"instanceId": {undatedID[:len(undatedID)-1]}}, 2, nil},
			{"combined_exact_filters", url.Values{"instanceId": {undatedID}, "elementId": {"review"}}, 1, []string{summaries[4].TaskID}},
			{"inclusive_from", url.Values{"dueFrom": {laterBound}}, 1, older},
			{"exclusive_before", url.Values{"dueBefore": {laterBound}}, 1, []string{newer}},
			{"bounded_range", url.Values{"dueFrom": {earlierBound}, "dueBefore": {laterBound}, "hasDueAt": {"true"}}, 1, []string{newer}},
			{"dated", url.Values{"hasDueAt": {"true"}, "sort": {"dueAsc"}}, 1, dated},
			{"undated", url.Values{"hasDueAt": {"false"}, "sort": {"dueAsc"}}, 1, undated},
		} {
			t.Run(tc.name, func(t *testing.T) { checkTasks(t, tc.query, tc.limit, tc.want) })
		}
		for _, tc := range []struct{ name, query string }{
			{"invalid_due_from", "dueFrom=not-an-instant"},
			{"invalid_due_before", "dueBefore=2026-02-31T12:00:00Z"},
			{"reversed_range", "dueFrom=" + laterBound + "&dueBefore=" + earlierBound},
			{"empty_range", "dueFrom=" + laterBound + "&dueBefore=" + laterBound},
			{"unknown_sort", "sort=unknown"},
			{"undated_with_from", "hasDueAt=false&dueFrom=" + earlierBound},
			{"undated_with_before", "hasDueAt=false&dueBefore=" + laterBound},
		} {
			t.Run(tc.name, func(t *testing.T) {
				l2cError(t, h.l2HTTP, "/v1/tasks?"+tc.query, http.StatusBadRequest, "INVALID_REQUEST")
			})
		}
		t.Run("cursor_bound_to_filters_and_sort", func(t *testing.T) {
			var page l2cPage[l2cTask]
			h.get(t, "/v1/tasks?limit=1&sort=dueAsc", &page)
			cursor := page.cursor(t)
			if cursor == "" {
				t.Fatal("expected continuation for first task page")
			}
			for _, query := range []url.Values{
				{"sort": {"createdAsc"}},
				{"sort": {"dueAsc"}, "elementId": {"review"}},
				{"sort": {"dueAsc"}, "hasDueAt": {"true"}},
				{"sort": {"dueAsc"}, "dueFrom": {earlierBound}},
				{"sort": {"dueAsc"}, "instanceId": {undatedID}},
			} {
				query.Set("limit", "1")
				query.Set("cursor", cursor)
				l2cError(t, h.l2HTTP, l2cQuery("/v1/tasks", query), http.StatusBadRequest, "INVALID_REQUEST")
			}
		})
	})
}
