package engine_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ssge/workflow/db/store"
	"github.com/ssge/workflow/internal/application"
	"github.com/ssge/workflow/internal/engine"
	"github.com/ssge/workflow/internal/model"
)

type repairFilter = application.InstanceFilter
type repairSummary = application.InstanceSummary

// JournalEntry uses *string for the optional element ID and RFC3339 UTC text for At.
type repairEntry = application.JournalEntry

func TestRepair(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			dsn := os.Getenv("WORKFLOW_TEST_POSTGRES_DSN")
			if driver == "postgres" && dsn == "" {
				t.Skip("set WORKFLOW_TEST_POSTGRES_DSN to run PostgreSQL contracts")
			}
			for _, tc := range []struct {
				name string
				test func(*testing.T, *harness)
			}{
				{"L1_edits_same_revision_sequential", func(t *testing.T, h *harness) { testCompetingEdits(t, h, false) }},
				{"L1_edits_same_revision_concurrent", func(t *testing.T, h *harness) { testCompetingEdits(t, h, true) }},
				{"L1_repair_N6_and_preserve_history", testRepairN6},
				{"L1_retry_without_repair_raises_once", testRetryWithoutRepair},
				{"L1_reject_terminal_edit", testRejectTerminalEdit},
				{"L1_retry_unfreezes_original_timer", testRetryUnfreezesTimer},
				{"command_lifecycle_and_missing_targets", testRepairCommandFailures},
				{"instance_list_filters_and_keyset", testInstanceListKeyset},
				{"history_pages_in_revision_order", testHistoryKeyset},
			} {
				t.Run(tc.name, func(t *testing.T) { tc.test(t, newHarness(t, driver, dsn)) })
			}
		})
	}
}

type repairResult struct {
	InstanceID string `json:"instanceId"`
	Revision   int64  `json:"revision"`
}

func repairCommand(kind, id, payload string) application.Command {
	return application.Command{Kind: application.CommandKind(kind), Target: map[string]string{"instanceId": id}, Payload: json.RawMessage(payload)}
}

func editRepair(id string, revision int64, set, unset string) application.Command {
	return repairCommand("EditVariables", id, fmt.Sprintf(`{"expectedRevision":%d,"set":%s,"unset":%s}`, revision, set, unset))
}

func retryRepair(id string, revision int64) application.Command {
	return repairCommand("RetryIncident", id, fmt.Sprintf(`{"expectedRevision":%d}`, revision))
}

func requireRepairResult(t *testing.T, h *harness, e *engine.Engine, receipt application.Receipt, id string, revision int64) {
	t.Helper()
	if got := success[repairResult](t, h.ctx, e, receipt); got != (repairResult{id, revision}) {
		t.Fatalf("repair result = %+v, want instance %s revision %d", got, id, revision)
	}
}

func requireRevisionConflict(t *testing.T, h *harness, e *engine.Engine, receipt application.Receipt, revision int64) {
	t.Helper()
	failure := failed(t, h.ctx, e, receipt, "REVISION_CONFLICT")
	raw, err := json.Marshal(failure.Details["currentRevision"])
	must(t, err)
	if string(raw) != fmt.Sprint(revision) {
		t.Fatalf("conflict details = %#v, want numeric currentRevision %d", failure.Details, revision)
	}
}

func getRepairInstance(t *testing.T, h *harness, e *engine.Engine, id string) application.Instance {
	t.Helper()
	instance, err := e.GetInstance(h.ctx, id)
	must(t, err)
	return instance
}

func requireRepairVariables(t *testing.T, in application.Instance, want string) {
	t.Helper()
	decode := func(raw string) map[string]any {
		var vars map[string]any
		d := json.NewDecoder(strings.NewReader(raw))
		d.UseNumber()
		must(t, d.Decode(&vars))
		return vars
	}
	if got := decode(string(in.Variables)); !reflect.DeepEqual(got, decode(want)) {
		t.Fatalf("instance %s variables = %s, want %s", in.InstanceID, in.Variables, want)
	}
}

func repairHistoryPage(h *harness, e *engine.Engine, id string, limit int, cursor string) (application.Page[repairEntry], error) {
	return e.GetInstanceHistory(h.ctx, id, limit, cursor)
}

func repairListPage(h *harness, e *engine.Engine, filter repairFilter, limit int, cursor string) (application.Page[repairSummary], error) {
	return e.ListInstances(h.ctx, filter, limit, cursor)
}

func readRepairHistory(t *testing.T, h *harness, e *engine.Engine, in application.Instance) []repairEntry {
	t.Helper()
	page, err := repairHistoryPage(h, e, in.InstanceID, 200, "")
	must(t, err)
	if int64(len(page.Items)) != in.Revision || page.NextCursor != nil {
		t.Fatalf("history does not contain one row per revision through %d: %+v", in.Revision, page)
	}
	for i, row := range page.Items {
		if row.InstanceID != in.InstanceID || row.Revision != int64(i+1) {
			t.Fatalf("history row %d has wrong identity/revision: %+v", i, row)
		}
		_, err := time.Parse(time.RFC3339, row.At)
		if err != nil || !strings.HasSuffix(row.At, "Z") {
			t.Fatalf("history row %d has invalid UTC timestamp %q", row.Revision, row.At)
		}
	}
	return page.Items
}

func requireHistoryAppend(t *testing.T, old, current []repairEntry, kinds ...string) {
	t.Helper()
	if len(current) != len(old)+len(kinds) || !reflect.DeepEqual(old, current[:len(old)]) {
		t.Fatalf("expected unchanged history plus %v; before=%+v after=%+v", kinds, old, current)
	}
	for i, kind := range kinds {
		if row := current[len(old)+i]; row.Kind != kind {
			t.Fatalf("revision %d kind = %s, want %s", row.Revision, row.Kind, kind)
		}
	}
}

func publishForRepair(t *testing.T, h *harness, e *engine.Engine, r *engine.Runner, key string, cmd application.Command) {
	t.Helper()
	pub := accept(t, h.ctx, e, key, cmd)
	runOnce(t, h.ctx, r, true)
	success[publication](t, h.ctx, e, pub)
}

func startForRepair(t *testing.T, h *harness, e *engine.Engine, r *engine.Runner, key, body string) application.Instance {
	t.Helper()
	created := accept(t, h.ctx, e, key, start(body))
	drain(t, h, r)
	return getRepairInstance(t, h, e, success[started](t, h.ctx, e, created).ID)
}

func testCompetingEdits(t *testing.T, h *harness, concurrent bool) {
	s, _ := h.connect(t)
	e, setup := engine.New(s, h.clock), h.runner(t, s, "setup")
	publishForRepair(t, h, e, setup, "publish", deployBundle(t,
		model.NewSource("wait.bpmn", taskModel("form", "")), repairForm(),
	))
	before := startForRepair(t, h, e, setup, "start", `{"processKey":"p","variables":{"winner":"neither","drop":"old","keep":{"n":6}}}`)
	checkInstance(t, h.ctx, e, before.InstanceID, before.Revision, "RUNNING")
	history := readRepairHistory(t, h, e, before)
	id := before.InstanceID
	cmdA := editRepair(id, before.Revision, `{"winner":"A","nullable":null}`, `["drop","absent"]`)
	a := accept(t, h.ctx, e, "edit-a", cmdA)
	cmdB := editRepair(id, before.Revision, `{"winner":"B","nullable":null}`, `["drop","absent"]`)
	if !concurrent {
		runOnce(t, h.ctx, setup, true)
		requireRepairResult(t, h, e, a, id, before.Revision+1)
	}
	// In the sequential variant the second edit is stale even at admission;
	// it must still get a pending operation and fail only when applied.
	b := accept(t, h.ctx, e, "edit-b", cmdB)
	if a.Status != "PENDING" || b.Status != "PENDING" || a.OperationID == b.OperationID {
		t.Fatalf("edits were not independently admitted: A=%+v B=%+v", a, b)
	}
	if concurrent {
		checkInstance(t, h.ctx, e, id, before.Revision, "RUNNING")
		runCompetingRepairs(t, h, e, s, a, b)
	} else {
		runOnce(t, h.ctx, setup, true)
	}
	runOnce(t, h.ctx, setup, false)

	opA, err := e.GetOperation(h.ctx, a.OperationID)
	must(t, err)
	winner, loser, value := a, b, "A"
	if opA.Status != "SUCCEEDED" && concurrent {
		winner, loser, value = b, a, "B"
	}
	revision := before.Revision + 1
	requireRepairResult(t, h, e, winner, id, revision)
	requireRevisionConflict(t, h, e, loser, revision)
	after := checkInstance(t, h.ctx, e, id, revision, "RUNNING")
	requireRepairVariables(t, after, fmt.Sprintf(`{"winner":%q,"nullable":null,"keep":{"n":6}}`, value))
	requireHistoryAppend(t, history, readRepairHistory(t, h, e, after), "VARIABLES_EDITED")

	replayCommand := editRepair(id, before.Revision, fmt.Sprintf(`{"nullable":null,"winner":%q}`, value), `["drop","absent"]`)
	replay := accept(t, h.ctx, e, "edit-"+strings.ToLower(value), replayCommand)
	if replay.OperationID != winner.OperationID || replay.Status != "SUCCEEDED" {
		t.Fatalf("replay = %+v, want completed winning operation %+v", replay, winner)
	}
	_, err = e.Accept(h.ctx, "edit-"+strings.ToLower(value), editRepair(id, revision, `{"winner":"changed"}`, `[]`))
	wantError(t, err, 409, "IDEMPOTENCY_CONFLICT")
	runOnce(t, h.ctx, setup, false)
}

func runCompetingRepairs(t *testing.T, h *harness, e *engine.Engine, s1 store.Store, receipts ...application.Receipt) {
	t.Helper()
	s2, _ := h.connect(t)
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	// Rendezvous after both claims but before starting either apply transaction.
	// Waiting inside a write transaction would deadlock under SQLite.
	hook := func() {
		ready <- struct{}{}
		select {
		case <-release:
		case <-h.ctx.Done():
		}
	}
	runners := []*engine.Runner{
		h.runner(t, applyHook{Store: s1, before: hook}, "edit-A"),
		h.runner(t, applyHook{Store: s2, before: hook}, "edit-B"),
	}
	results := make(chan error, len(runners))
	for _, r := range runners {
		go func() {
			_, err := r.RunOnce(h.ctx)
			results <- err
		}()
	}
	for range runners {
		select {
		case <-ready:
		case err := <-results:
			close(release)
			<-results
			t.Fatalf("runner returned before both edits reached apply: %v", err)
		case <-h.ctx.Done():
			close(release)
			for range runners {
				<-results
			}
			t.Fatal("both runners did not reach apply")
		}
	}
	close(release)
	for range runners {
		if err := <-results; err != nil && !errors.Is(err, store.ErrConflict) && !errors.Is(err, store.ErrLeaseLost) {
			t.Error(err)
		}
	}
	if t.Failed() {
		t.FailNow()
	}

	recover := h.runner(t, s2, "recover-edits")
	for range 8 {
		settled := true
		for _, receipt := range receipts {
			op, err := e.GetOperation(h.ctx, receipt.OperationID)
			must(t, err)
			settled = settled && op.Status != "PENDING"
		}
		if settled {
			return
		}
		h.clock.Advance(lease)
		if _, err := recover.RunOnce(h.ctx); err != nil && !errors.Is(err, store.ErrConflict) && !errors.Is(err, store.ErrLeaseLost) {
			t.Fatal(err)
		}
	}
	t.Fatal("competing edits did not settle")
}

const repairN6Model = `<definitions xmlns="http://www.omg.org/spec/BPMN/20100524/MODEL" xmlns:z="http://camunda.org/schema/zeebe/1.0">
  <process id="p" isExecutable="true">
    <startEvent id="begin"/>
    <scriptTask id="add"><extensionElements><z:script expression="= amount + 1" resultVariable="result"/></extensionElements></scriptTask>
    <endEvent id="end"/>
    <sequenceFlow id="one" sourceRef="begin" targetRef="add"/>
    <sequenceFlow id="two" sourceRef="add" targetRef="end"/>
  </process>
</definitions>`

func startRepairN6(t *testing.T, h *harness, e *engine.Engine, r *engine.Runner) application.Instance {
	t.Helper()
	publishForRepair(t, h, e, r, "publish", deploySource(t, repairN6Model))
	before := startForRepair(t, h, e, r, "start", `{"processKey":"p","variables":{"amount":"bad"}}`)
	requireAmountIncident(t, before)
	requireRepairVariables(t, before, `{"amount":"bad"}`)
	return before
}

func requireAmountIncident(t *testing.T, in application.Instance) {
	t.Helper()
	if in.Status != "INCIDENT" || in.Incident == nil || in.Incident.Code != "EVALUATION_ERROR" || in.Incident.ElementID != "add" {
		t.Fatalf("expected an evaluation incident at add, got %+v", in)
	}
}

func testRepairN6(t *testing.T, h *harness) {
	s, _ := h.connect(t)
	e, r := engine.New(s, h.clock), h.runner(t, s, "A")
	before := startRepairN6(t, h, e, r)
	id := before.InstanceID
	history := readRepairHistory(t, h, e, before)
	if last := history[len(history)-1]; last.Kind != "INCIDENT_RAISED" || last.ElementID == nil || *last.ElementID != "add" {
		t.Fatalf("unexpected initial incident journal entry: %+v", last)
	}

	h.clock.Advance(time.Second)
	edit := accept(t, h.ctx, e, "repair", editRepair(id, before.Revision, `{"amount":41}`, `[]`))
	runOnce(t, h.ctx, r, true)
	requireRepairResult(t, h, e, edit, id, before.Revision+1)
	edited := checkInstance(t, h.ctx, e, id, before.Revision+1, "INCIDENT")
	if !reflect.DeepEqual(edited.Incident, before.Incident) {
		t.Fatalf("edit cleared or changed the incident: before=%+v after=%+v", before.Incident, edited.Incident)
	}
	requireRepairVariables(t, edited, `{"amount":41}`)
	requireHistoryAppend(t, history, readRepairHistory(t, h, e, edited), "VARIABLES_EDITED")
	runOnce(t, h.ctx, r, false)

	// Retry based on the old incident revision must not undo the repair.
	stale := accept(t, h.ctx, e, "stale-retry", retryRepair(id, before.Revision))
	runOnce(t, h.ctx, r, true)
	requireRevisionConflict(t, h, e, stale, edited.Revision)
	checkInstance(t, h.ctx, e, id, edited.Revision, "INCIDENT")

	h.clock.Advance(time.Second)
	retry := accept(t, h.ctx, e, "retry", retryRepair(id, edited.Revision))
	runOnce(t, h.ctx, r, true)
	requireRepairResult(t, h, e, retry, id, edited.Revision+1)
	running := checkInstance(t, h.ctx, e, id, edited.Revision+1, "RUNNING")
	if running.Incident != nil {
		t.Fatalf("retry left incident visible: %+v", running.Incident)
	}
	requireRepairVariables(t, running, `{"amount":41}`)
	requireHistoryAppend(t, history, readRepairHistory(t, h, e, running), "VARIABLES_EDITED", "INCIDENT_RETRIED")

	// The requeued transition is durable and does not belong to the retry runner.
	s2, _ := h.connect(t)
	h.clock.Advance(time.Second)
	drain(t, h, h.runner(t, s2, "B"))
	final := checkInstance(t, h.ctx, e, id, running.Revision+2, "COMPLETED")
	requireRepairVariables(t, final, `{"amount":41,"result":42}`)
	after := readRepairHistory(t, h, e, final)
	requireHistoryAppend(t, history, after, "VARIABLES_EDITED", "INCIDENT_RETRIED", "STEP", "COMPLETED")
	if step := after[len(after)-2]; step.ElementID == nil || *step.ElementID != "add" {
		t.Fatalf("expected exactly one successful result-writing step at add, got %+v", step)
	}
	replay := accept(t, h.ctx, e, "retry", retryRepair(id, edited.Revision))
	if replay.OperationID != retry.OperationID || replay.Status != "SUCCEEDED" {
		t.Fatalf("retry replay = %+v, want completed original operation %+v", replay, retry)
	}
	_, err := e.Accept(h.ctx, "retry", retryRepair(id, final.Revision))
	wantError(t, err, 409, "IDEMPOTENCY_CONFLICT")
	runOnce(t, h.ctx, r, false)
}

func testRetryWithoutRepair(t *testing.T, h *harness) {
	s, _ := h.connect(t)
	e, r := engine.New(s, h.clock), h.runner(t, s, "A")
	before := startRepairN6(t, h, e, r)
	id := before.InstanceID
	history := readRepairHistory(t, h, e, before)
	h.clock.Advance(2 * lease)
	runOnce(t, h.ctx, r, false)
	checkInstance(t, h.ctx, e, id, before.Revision, "INCIDENT")

	receipt := accept(t, h.ctx, e, "retry-unfixed", retryRepair(id, before.Revision))
	runOnce(t, h.ctx, r, true)
	requireRepairResult(t, h, e, receipt, id, before.Revision+1)
	runOnce(t, h.ctx, r, true)
	after := checkInstance(t, h.ctx, e, id, before.Revision+2, "INCIDENT")
	requireAmountIncident(t, after)
	requireRepairVariables(t, after, `{"amount":"bad"}`)
	requireHistoryAppend(t, history, readRepairHistory(t, h, e, after), "INCIDENT_RETRIED", "INCIDENT_RAISED")
	h.clock.Advance(2 * lease)
	runOnce(t, h.ctx, r, false)
	checkInstance(t, h.ctx, e, id, after.Revision, "INCIDENT")
}

func testRejectTerminalEdit(t *testing.T, h *harness) {
	s, _ := h.connect(t)
	e, r := engine.New(s, h.clock), h.runner(t, s, "A")
	publishForRepair(t, h, e, r, "publish", deploy(t, "end"))
	before := startForRepair(t, h, e, r, "start", `{"processKey":"p","variables":{"x":1}}`)
	checkInstance(t, h.ctx, e, before.InstanceID, before.Revision, "COMPLETED")
	history := readRepairHistory(t, h, e, before)

	receipt := accept(t, h.ctx, e, "edit-terminal", editRepair(before.InstanceID, before.Revision, `{}`, `["x"]`))
	runOnce(t, h.ctx, r, true)
	failed(t, h.ctx, e, receipt, "INVALID_STATE")
	after := checkInstance(t, h.ctx, e, before.InstanceID, before.Revision, "COMPLETED")
	requireRepairVariables(t, after, `{"x":1}`)
	requireHistoryAppend(t, history, readRepairHistory(t, h, e, after))
}

func testRepairCommandFailures(t *testing.T, h *harness) {
	s, _ := h.connect(t)
	e, r := engine.New(s, h.clock), h.runner(t, s, "A")
	publishForRepair(t, h, e, r, "publish", deployBundle(t,
		model.NewSource("wait.bpmn", taskModel("form", "")), repairForm(),
	))
	running := startForRepair(t, h, e, r, "start", `{"processKey":"p"}`)
	history := readRepairHistory(t, h, e, running)
	for _, tc := range []struct {
		key, code string
		command   application.Command
	}{
		{"retry-running", "INVALID_STATE", retryRepair(running.InstanceID, running.Revision)},
		{"retry-missing", "NOT_FOUND", retryRepair("unknown-instance", 1)},
		{"edit-missing", "NOT_FOUND", editRepair("unknown-instance", 1, `{"x":2}`, `[]`)},
	} {
		receipt := accept(t, h.ctx, e, tc.key, tc.command)
		runOnce(t, h.ctx, r, true)
		failed(t, h.ctx, e, receipt, tc.code)
	}
	after := checkInstance(t, h.ctx, e, running.InstanceID, running.Revision, "RUNNING")
	requireHistoryAppend(t, history, readRepairHistory(t, h, e, after))
}

func repairForm() model.Source {
	return model.NewSource("form.form", `{"id":"form","type":"default","schemaVersion":19,"components":[{"type":"textfield","key":"field"}]}`)
}

// Both exits from the task converge before the parallel join so that the
// branch contributes exactly one incoming flow, as required by the R1 profile.
const repairTimerModel = `<definitions xmlns="http://www.omg.org/spec/BPMN/20100524/MODEL" xmlns:z="http://camunda.org/schema/zeebe/1.0">
  <process id="p" isExecutable="true">
    <startEvent id="begin"/><parallelGateway id="fork"/>
    <userTask id="wait"><extensionElements><z:userTask/><z:formDefinition formId="form"/></extensionElements></userTask>
    <boundaryEvent id="alarm" attachedToRef="wait"><timerEventDefinition><timeDuration>PT1S</timeDuration></timerEventDefinition></boundaryEvent>
    <exclusiveGateway id="merge"/>
    <userTask id="trigger"><extensionElements><z:userTask/><z:formDefinition formId="form"/></extensionElements></userTask>
    <scriptTask id="add"><extensionElements><z:script expression="= amount + 1" resultVariable="result"/></extensionElements></scriptTask>
    <parallelGateway id="join"/><endEvent id="end"/>
    <sequenceFlow id="enter" sourceRef="begin" targetRef="fork"/>
    <sequenceFlow id="left" sourceRef="fork" targetRef="wait"/>
    <sequenceFlow id="right" sourceRef="fork" targetRef="trigger"/>
    <sequenceFlow id="trigger-add" sourceRef="trigger" targetRef="add"/>
    <sequenceFlow id="normal" sourceRef="wait" targetRef="merge"/>
    <sequenceFlow id="timeout" sourceRef="alarm" targetRef="merge"/>
    <sequenceFlow id="left-done" sourceRef="merge" targetRef="join"/>
    <sequenceFlow id="right-done" sourceRef="add" targetRef="join"/>
    <sequenceFlow id="exit" sourceRef="join" targetRef="end"/>
  </process>
</definitions>`

func testRetryUnfreezesTimer(t *testing.T, h *harness) {
	s, _ := h.connect(t)
	e, r := engine.New(s, h.clock), h.runner(t, s, "A")
	publishForRepair(t, h, e, r, "publish", deployBundle(t,
		model.NewSource("timer.bpmn", repairTimerModel), repairForm(),
	))
	// Park both branches before releasing the script branch to fail.
	running := startForRepair(t, h, e, r, "start", `{"processKey":"p","variables":{"amount":"bad"}}`)
	id := running.InstanceID
	tasks := openTaskIDs(t, h.ctx, e, id)
	if len(tasks) != 2 || tasks["wait"] == "" || tasks["trigger"] == "" {
		t.Fatalf("expected two open branches before triggering the incident: %+v", tasks)
	}
	task, err := e.GetTask(h.ctx, tasks["wait"])
	must(t, err)
	if task.ElementID != "wait" || task.DueAt == nil || !task.DueAt.Equal(task.CreatedAt.Add(time.Second)) {
		t.Fatalf("expected an armed PT1S wait: %+v", task)
	}
	due := *task.DueAt
	trigger := accept(t, h.ctx, e, "trigger", complete(tasks["trigger"], `{}`))
	drain(t, h, r)
	success[repairResult](t, h.ctx, e, trigger)
	incident := getRepairInstance(t, h, e, id)
	requireAmountIncident(t, incident)

	h.clock.Advance(2 * time.Second)
	frozenAttempt := accept(t, h.ctx, e, "frozen-submit", complete(task.TaskID, `{"field":"must not write"}`))
	runOnce(t, h.ctx, r, true)
	failed(t, h.ctx, e, frozenAttempt, "INSTANCE_IN_INCIDENT")
	runOnce(t, h.ctx, r, false)
	checkInstance(t, h.ctx, e, id, incident.Revision, "INCIDENT")
	checkWait := func(status string) application.Task {
		t.Helper()
		got, err := e.GetTask(h.ctx, task.TaskID)
		must(t, err)
		if got.Status != status || got.DueAt == nil || !got.DueAt.Equal(due) {
			t.Fatalf("deadline/status after freeze = %+v, want %s with dueAt %s", got, status, due)
		}
		return got
	}
	checkWait("OPEN")

	edit := accept(t, h.ctx, e, "repair", editRepair(id, incident.Revision, `{"amount":5}`, `[]`))
	runOnce(t, h.ctx, r, true)
	requireRepairResult(t, h, e, edit, id, incident.Revision+1)
	runOnce(t, h.ctx, r, false)
	checkWait("OPEN")
	retry := accept(t, h.ctx, e, "retry", retryRepair(id, incident.Revision+1))
	runOnce(t, h.ctx, r, true)
	requireRepairResult(t, h, e, retry, id, incident.Revision+2)
	checkWait("OPEN")

	// No extra clock advance or client submission makes the original timer eligible.
	drain(t, h, r)
	closed := checkWait("CANCELLED")
	if closed.Reason == nil || *closed.Reason != "TIMER" || closed.ClosedAt == nil || !closed.ClosedAt.Equal(h.clock.Now()) {
		t.Fatalf("overdue wait did not close by timer immediately after retry: %+v", closed)
	}
	final := getRepairInstance(t, h, e, id)
	if final.Status != "COMPLETED" {
		t.Fatalf("timer exit and retried branch did not join: %+v", final)
	}
	requireRepairVariables(t, final, `{"amount":5,"result":6}`)
	var fires int
	for _, row := range readRepairHistory(t, h, e, final) {
		if row.Kind == "STEP" && row.ElementID != nil && *row.ElementID == "alarm" {
			fires++
			if row.Revision <= incident.Revision+2 {
				t.Fatalf("timer fired before retry: %+v", row)
			}
		}
	}
	if fires != 1 {
		t.Fatalf("timer fired %d times, want one", fires)
	}
}

func testInstanceListKeyset(t *testing.T, h *harness) {
	s, _ := h.connect(t)
	e, r := engine.New(s, h.clock), h.runner(t, s, "A")
	wait := deployBundle(t, model.NewSource("wait.bpmn", taskModel("form", "")), repairForm())
	publishForRepair(t, h, e, r, "p-v1", wait)
	// Use keys whose generated IDs do not sort in creation order, including
	// the two instances with the same timestamp.
	a := startForRepair(t, h, e, r, "start-a", `{"processKey":"p"}`)
	b := startForRepair(t, h, e, r, "start-b", `{"processKey":"p"}`)
	h.clock.Advance(time.Second)
	publishForRepair(t, h, e, r, "p-v2", deploySource(t, repairN6Model))
	c := startForRepair(t, h, e, r, "start-incident", `{"processKey":"p","variables":{"amount":"bad"}}`)
	d := startForRepair(t, h, e, r, "start-d", `{"processKey":"p","variables":{"amount":2}}`)
	publishForRepair(t, h, e, r, "pp-v1", deployBundle(t,
		model.NewSource("wait.bpmn", strings.Replace(taskModel("form", ""), `id="p"`, `id="pp"`, 1)), repairForm(),
	))
	other := startForRepair(t, h, e, r, "start-e", `{"processKey":"pp"}`)

	for _, tc := range []struct {
		name   string
		filter repairFilter
		want   []application.Instance
	}{
		{"all", repairFilter{}, []application.Instance{a, b, c, d, other}},
		{"process", repairFilter{ProcessKey: "p"}, []application.Instance{a, b, c, d}},
		{"version", repairFilter{Version: 1}, []application.Instance{a, b, other}},
		{"running", repairFilter{Status: "RUNNING"}, []application.Instance{a, b, other}},
		{"completed", repairFilter{Status: "COMPLETED"}, []application.Instance{d}},
		{"intersection", repairFilter{ProcessKey: "p", Version: 2, Status: "INCIDENT"}, []application.Instance{c}},
		{"no matches", repairFilter{ProcessKey: "p", Version: 1, Status: "INCIDENT"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slices.SortFunc(tc.want, func(x, y application.Instance) int {
				if order := x.CreatedAt.Compare(y.CreatedAt); order != 0 {
					return order
				}
				return strings.Compare(x.InstanceID, y.InstanceID)
			})
			cursor := ""
			for i := 0; ; i++ {
				page, err := repairListPage(h, e, tc.filter, 1, cursor)
				must(t, err)
				if len(tc.want) == 0 {
					if page.Items == nil || len(page.Items) != 0 || page.NextCursor != nil {
						t.Fatalf("no matches returned %+v", page)
					}
					break
				}
				if len(page.Items) != 1 {
					t.Fatalf("page %d = %+v, want one summary", i, page)
				}
				want := tc.want[i]
				got := page.Items[0]
				if got.InstanceID != want.InstanceID || got.ProcessKey != want.ProcessKey || got.Version != want.Version ||
					got.Status != want.Status || got.Revision != want.Revision || !got.CreatedAt.Equal(want.CreatedAt) || !reflect.DeepEqual(got.EndedAt, want.EndedAt) {
					t.Fatalf("page %d summary = %+v, want metadata for %+v", i, got, want)
				}
				if i == len(tc.want)-1 {
					if page.NextCursor != nil {
						t.Fatalf("last page has a cursor: %+v", page)
					}
					break
				}
				if page.NextCursor == nil || *page.NextCursor == "" || *page.NextCursor == cursor {
					t.Fatalf("page %d has no advancing cursor: %+v", i, page)
				}
				cursor = *page.NextCursor
			}
		})
	}

	filter := repairFilter{ProcessKey: "p", Version: 1, Status: "RUNNING"}
	first, err := repairListPage(h, e, filter, 1, "")
	must(t, err)
	if len(first.Items) != 1 || first.NextCursor == nil || *first.NextCursor == "" {
		t.Fatalf("expected a cursor for a two-instance filtered list, got %+v", first)
	}
	for _, changed := range []repairFilter{
		{ProcessKey: "pp", Version: 1, Status: "RUNNING"},
		{ProcessKey: "p", Version: 2, Status: "RUNNING"},
		{ProcessKey: "p", Version: 1, Status: "INCIDENT"},
	} {
		_, err = repairListPage(h, e, changed, 1, *first.NextCursor)
		wantError(t, err, 400, "INVALID_REQUEST")
	}
	_, err = repairListPage(h, e, filter, 1, "!invalid!")
	wantError(t, err, 400, "INVALID_REQUEST")

	// If the first key disappears from the filter, an offset-based cursor
	// skips the remaining row, even though its key is still after the cursor.
	task := firstOpenTask(t, h.ctx, e, first.Items[0].InstanceID)
	submission := accept(t, h.ctx, e, "finish-first", complete(task.TaskID, `{}`))
	drain(t, h, r)
	success[repairResult](t, h.ctx, e, submission)
	second, err := repairListPage(h, e, filter, 200, *first.NextCursor)
	must(t, err)
	if len(second.Items) != 1 || second.Items[0].InstanceID == first.Items[0].InstanceID || second.NextCursor != nil {
		t.Fatalf("cursor did not continue after a key that no longer matches: %+v", second)
	}
}

func testHistoryKeyset(t *testing.T, h *harness) {
	s, _ := h.connect(t)
	e, r := engine.New(s, h.clock), h.runner(t, s, "A")
	publishForRepair(t, h, e, r, "publish", deploySource(t, repairN6Model))
	in := startForRepair(t, h, e, r, "start", `{"processKey":"p","variables":{"amount":2}}`)
	other := startForRepair(t, h, e, r, "other", `{"processKey":"p","variables":{"amount":3}}`)
	all := readRepairHistory(t, h, e, in)
	if in.Status != "COMPLETED" || len(all) != 4 {
		t.Fatalf("expected four revisions through completion, got %+v", all)
	}
	for i, want := range []string{"STARTED", "STEP", "STEP", "COMPLETED"} {
		if all[i].Kind != want {
			t.Fatalf("revision %d kind = %q, want %q", i+1, all[i].Kind, want)
		}
	}
	first, err := repairHistoryPage(h, e, in.InstanceID, 2, "")
	must(t, err)
	if !reflect.DeepEqual(first.Items, all[:2]) || first.NextCursor == nil || *first.NextCursor == "" {
		t.Fatalf("first history page = %+v, want revisions 1–2 and a cursor", first)
	}
	next, err := repairHistoryPage(h, e, in.InstanceID, 2, *first.NextCursor)
	must(t, err)
	if !reflect.DeepEqual(next.Items, all[2:]) || next.NextCursor != nil {
		t.Fatalf("last history page = %+v, want revisions 3–4 and no cursor", next)
	}
	_, err = repairHistoryPage(h, e, other.InstanceID, 2, *first.NextCursor)
	wantError(t, err, 400, "INVALID_REQUEST")
	_, err = repairHistoryPage(h, e, in.InstanceID, 2, "!invalid!")
	wantError(t, err, 400, "INVALID_REQUEST")
	_, err = repairHistoryPage(h, e, "unknown-instance", 2, "")
	wantError(t, err, 404, "NOT_FOUND")
}
