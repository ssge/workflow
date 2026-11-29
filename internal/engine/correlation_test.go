package engine_test

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/ssge/workflow/db/store"
	"github.com/ssge/workflow/internal/application"
	"github.com/ssge/workflow/internal/engine"
	"github.com/ssge/workflow/internal/model"
)

func TestCorrelation(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			dsn := os.Getenv("WORKFLOW_TEST_POSTGRES_DSN")
			if driver == "postgres" && dsn == "" {
				t.Skip("set WORKFLOW_TEST_POSTGRES_DSN to run PostgreSQL contracts")
			}
			for _, tc := range []struct {
				name string
				test func(*testing.T, *correlationHarness)
			}{
				{"L4_wrong_key_no_advance", testWrongCorrelationKey},
				{"L4_no_prewait_buffering", testNoPrewaitBuffering},
				{"L4_match_at_apply_time", testCorrelationAtApplyTime},
				{"L4_duplicate_pair_incident", testDuplicateSubscription},
				{"L4_correlate_merges_and_resumes_once", testCorrelationMerge},
				{"L4_same_key_replay_single_resume", testCorrelationReplay},
				{"L4_frozen_subscription_survives_retry", testFrozenSubscription},
				{"L4_concurrent_correlates_one_winner", testConcurrentCorrelation},
				{"L4_pair_freed_after_consumption", testSubscriptionReuse},
				{"L4_invalid_evaluated_keys_incident", testInvalidSubscriptionKeys},
				{"L4_wait_retains_version_pin", testPinnedSubscription},
			} {
				t.Run(tc.name, func(t *testing.T) {
					h := newHarness(t, driver, dsn)
					s, _ := h.connect(t)
					tc.test(t, &correlationHarness{h, s, engine.New(s, h.clock), h.runner(t, s, "correlation")})
				})
			}
		})
	}
}

const (
	messageName  = "Order delivered"
	messageKey   = "order-42"
	initialOrder = `{"orderId":"42","count":0}`
)

var correlationForm = model.NewSource("gate.form", `{"id":"form","type":"default","schemaVersion":19,"components":[]}`)

type correlationHarness struct {
	*harness
	store  store.Store
	engine *engine.Engine
	runner *engine.Runner
}

func correlationFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../testdata/correlation/" + name)
	must(t, err)
	return string(b)
}

func (h *correlationHarness) publish(t *testing.T, key string, version int64, source string, resources ...model.Source) {
	t.Helper()
	cmd := deployBundle(t, append([]model.Source{model.NewSource("wait.bpmn", source)}, resources...)...)
	r := accept(t, h.ctx, h.engine, key, cmd)
	runOnce(t, h.ctx, h.runner, true)
	if got := success[publication](t, h.ctx, h.engine, r); got != (publication{"correlation", version}) {
		t.Fatalf("publication = %+v, want correlation version %d", got, version)
	}
}

func (h *correlationHarness) start(t *testing.T, key, vars string) application.Instance {
	t.Helper()
	return startForRepair(t, h.harness, h.engine, h.runner, key, `{"processKey":"correlation","variables":`+vars+`}`)
}

func (h *correlationHarness) wait(t *testing.T, key, vars string) application.Instance {
	t.Helper()
	in := h.start(t, key, vars)
	if in.Status != "RUNNING" || in.Incident != nil || in.EndedAt != nil {
		t.Fatalf("expected a running wait, got %+v", in)
	}
	requireRepairVariables(t, in, vars)
	return in
}

func correlate(name, key, vars string) application.Command {
	return application.Command{
		Kind: application.Correlate, Target: map[string]string{},
		Payload: json.RawMessage(fmt.Sprintf(`{"messageName":%q,"correlationKey":%q,"variables":%s}`, name, key, vars)),
	}
}

func (h *correlationHarness) submit(t *testing.T, key string, cmd application.Command) application.Receipt {
	t.Helper()
	r := accept(t, h.ctx, h.engine, key, cmd)
	if r.OperationID == "" || r.Status != "PENDING" {
		t.Fatalf("new command = %+v, want pending receipt", r)
	}
	return r
}

func (h *correlationHarness) history(t *testing.T, in application.Instance) []repairEntry {
	t.Helper()
	return readRepairHistory(t, h.harness, h.engine, in)
}

func (h *correlationHarness) unchanged(t *testing.T, before application.Instance, journal []repairEntry) {
	t.Helper()
	after := getRepairInstance(t, h.harness, h.engine, before.InstanceID)
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(journal, h.history(t, after)) {
		t.Fatalf("instance or journal changed: before=%+v after=%+v", before, after)
	}
}

func (h *correlationHarness) noMatch(t *testing.T, key string, cmd application.Command) application.Receipt {
	t.Helper()
	r := h.submit(t, key, cmd)
	drain(t, h.harness, h.runner)
	failed(t, h.ctx, h.engine, r, "NO_SUBSCRIPTION")
	return r
}

func (h *correlationHarness) resumed(t *testing.T, r application.Receipt, before application.Instance) {
	t.Helper()
	fields := success[map[string]json.RawMessage](t, h.ctx, h.engine, r)
	if len(fields) != 2 || len(fields["instanceId"]) == 0 || len(fields["revision"]) == 0 {
		t.Fatalf("Correlate result must have only instanceId and revision: %v", fields)
	}
	var got repairResult
	must(t, json.Unmarshal(fields["instanceId"], &got.InstanceID))
	must(t, json.Unmarshal(fields["revision"], &got.Revision))
	if want := (repairResult{before.InstanceID, before.Revision + 1}); got != want {
		t.Fatalf("Correlate result = %+v, want %+v", got, want)
	}
}

func testWrongCorrelationKey(t *testing.T, h *correlationHarness) {
	h.publish(t, "publish", 1, correlationFixture(t, "wait.bpmn"))
	wait := h.wait(t, "start", initialOrder)
	history := h.history(t, wait)
	h.noMatch(t, "wrong-key", correlate(messageName, "order-24", `{"count":900}`))
	h.noMatch(t, "wrong-name", correlate("Await shipment", messageKey, `{"count":900}`))
	h.unchanged(t, wait, history)

	r := h.submit(t, "right", correlate(messageName, messageKey, `{}`))
	drain(t, h.harness, h.runner)
	h.resumed(t, r, wait)
	end := checkInstance(t, h.ctx, h.engine, wait.InstanceID, wait.Revision+3, "COMPLETED")
	requireRepairVariables(t, end, `{"orderId":"42","count":1}`)
}

func gatedCorrelationModel(t *testing.T) string {
	t.Helper()
	return strings.NewReplacer(
		`<bpmn:intermediateCatchEvent`, `<bpmn:userTask id="gate"><bpmn:extensionElements><zeebe:userTask/><zeebe:formDefinition formId="form"/></bpmn:extensionElements></bpmn:userTask>
		<bpmn:sequenceFlow id="afterGate" sourceRef="gate" targetRef="catch"/><bpmn:intermediateCatchEvent`,
		`<bpmn:incoming>enter</bpmn:incoming>`, `<bpmn:incoming>afterGate</bpmn:incoming>`,
		`sourceRef="begin" targetRef="catch"`, `sourceRef="begin" targetRef="gate"`,
	).Replace(correlationFixture(t, "wait.bpmn"))
}

func testNoPrewaitBuffering(t *testing.T, h *correlationHarness) {
	h.publish(t, "publish", 1, gatedCorrelationModel(t), correlationForm)
	upstream := h.wait(t, "start", initialOrder)
	task := firstOpenTask(t, h.ctx, h.engine, upstream.InstanceID)
	cmd := correlate(messageName, messageKey, `{"count":7,"value":"from message"}`)
	history := h.history(t, upstream)
	early := h.noMatch(t, "early", cmd)
	h.unchanged(t, upstream, history)

	completed := h.submit(t, "open-gate", complete(task.TaskID, `{}`))
	drain(t, h.harness, h.runner)
	success[repairResult](t, h.ctx, h.engine, completed)
	waiting := getRepairInstance(t, h.harness, h.engine, upstream.InstanceID)
	if waiting.Status != "RUNNING" || waiting.Revision <= upstream.Revision {
		t.Fatalf("after upstream task closed, expected a running message wait: %+v", waiting)
	}
	requireRepairVariables(t, waiting, initialOrder)
	if replay := accept(t, h.ctx, h.engine, "early", cmd); replay.OperationID != early.OperationID || replay.Status != "FAILED" {
		t.Fatalf("pre-wait failure was not immutable: %+v", replay)
	}
	failed(t, h.ctx, h.engine, early, "NO_SUBSCRIPTION")
	runOnce(t, h.ctx, h.runner, false)

	r := h.submit(t, "fresh", cmd)
	drain(t, h.harness, h.runner)
	h.resumed(t, r, waiting)
	requireRepairVariables(t, checkInstance(t, h.ctx, h.engine, waiting.InstanceID, waiting.Revision+3, "COMPLETED"), `{"orderId":"42","count":8,"value":"from message"}`)
}

func testCorrelationAtApplyTime(t *testing.T, h *correlationHarness) {
	h.publish(t, "publish", 1, gatedCorrelationModel(t), correlationForm)
	upstream := h.wait(t, "start", initialOrder)
	task := firstOpenTask(t, h.ctx, h.engine, upstream.InstanceID)
	r := h.submit(t, "match", correlate(messageName, messageKey, `{"count":12}`))

	// Hold the Correlate lease before apply, while another runner opens the wait.
	s, _ := h.connect(t)
	ready, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	worker := h.harness.runner(t, applyHook{Store: s, before: func() { close(ready); <-release }}, "paused-correlation")
	done := make(chan struct{})
	var applyErr error
	go func() {
		defer close(done)
		worked, err := worker.RunOnce(h.ctx)
		if err == nil && !worked {
			err = fmt.Errorf("runner did not apply Correlate")
		}
		applyErr = err
	}()
	// Always join the goroutine, including when a setup assertion fails.
	t.Cleanup(func() {
		unblock()
		select {
		case <-done:
		case <-h.ctx.Done():
		}
	})
	select {
	case <-ready:
	case <-done:
		t.Fatalf("runner returned before apply: %v", applyErr)
	case <-h.ctx.Done():
		t.Fatal(h.ctx.Err())
	}
	gate := h.submit(t, "release-gate", complete(task.TaskID, `{}`))
	drain(t, h.harness, h.runner)
	success[repairResult](t, h.ctx, h.engine, gate)
	wait := getRepairInstance(t, h.harness, h.engine, upstream.InstanceID)
	requireRepairVariables(t, wait, initialOrder)
	unblock()
	select {
	case <-done:
		must(t, applyErr)
	case <-h.ctx.Done():
		t.Fatal(h.ctx.Err())
	}
	h.resumed(t, r, wait)
	drain(t, h.harness, h.runner)
	requireRepairVariables(t, checkInstance(t, h.ctx, h.engine, wait.InstanceID, wait.Revision+3, "COMPLETED"), `{"orderId":"42","count":13}`)
}

func testDuplicateSubscription(t *testing.T, h *correlationHarness) {
	source := correlationFixture(t, "wait.bpmn")
	h.publish(t, "publish", 1, source)
	first := h.wait(t, "start-first", initialOrder)
	history := h.history(t, first)
	// The pair is unique across version pins, not just within a deployment.
	h.publish(t, "publish-again", 2, source)
	second := h.start(t, "start-second", initialOrder)
	if second.Version != 2 || second.Status != "INCIDENT" || second.Incident == nil || second.Incident.Code != "AMBIGUOUS_SUBSCRIPTION" || second.Incident.ElementID != "catch" {
		t.Fatalf("second wait did not raise AMBIGUOUS_SUBSCRIPTION at catch: %+v", second)
	}
	secondHistory := h.history(t, second)
	other := h.wait(t, "start-different-key", `{"orderId":"43","count":0}`)
	otherHistory := h.history(t, other)
	h.unchanged(t, first, history)

	r := h.submit(t, "first-match", correlate(messageName, messageKey, `{"count":4}`))
	drain(t, h.harness, h.runner)
	h.resumed(t, r, first)
	requireRepairVariables(t, checkInstance(t, h.ctx, h.engine, first.InstanceID, first.Revision+3, "COMPLETED"), `{"orderId":"42","count":5}`)
	h.noMatch(t, "no-second-match", correlate(messageName, messageKey, `{}`))
	h.unchanged(t, second, secondHistory)
	h.unchanged(t, other, otherHistory)
	r = h.submit(t, "other-match", correlate(messageName, "order-43", `{}`))
	drain(t, h.harness, h.runner)
	h.resumed(t, r, other)
}

func testCorrelationMerge(t *testing.T, h *correlationHarness) {
	h.publish(t, "publish", 1, correlationFixture(t, "wait.bpmn"))
	wait := h.wait(t, "start", `{"orderId":"42","count":0,"preserved":[1,null],"replace":{"old":1},"nullable":true}`)
	history := h.history(t, wait)
	r := h.submit(t, "match", correlate(messageName, messageKey, `{"count":9,"replace":{"new":2},"nullable":null,"added":"message"}`))
	h.unchanged(t, wait, history)
	runOnce(t, h.ctx, h.runner, true)
	h.resumed(t, r, wait)
	after := checkInstance(t, h.ctx, h.engine, wait.InstanceID, wait.Revision+1, "RUNNING")
	requireRepairVariables(t, after, `{"orderId":"42","count":9,"preserved":[1,null],"replace":{"new":2},"nullable":null,"added":"message"}`)
	requireHistoryAppend(t, history, h.history(t, after), "STEP")

	drain(t, h.harness, h.runner)
	end := checkInstance(t, h.ctx, h.engine, wait.InstanceID, wait.Revision+3, "COMPLETED")
	requireRepairVariables(t, end, `{"orderId":"42","count":10,"preserved":[1,null],"replace":{"new":2},"nullable":null,"added":"message"}`)
	requireHistoryAppend(t, history, h.history(t, end), "STEP", "STEP", "COMPLETED")
}

func testCorrelationReplay(t *testing.T, h *correlationHarness) {
	h.publish(t, "publish", 1, correlationFixture(t, "wait.bpmn"))
	wait := h.wait(t, "start", initialOrder)
	history := h.history(t, wait)
	cmd := correlate(messageName, messageKey, `{"count":9,"tag":"msg"}`)
	r := h.submit(t, "key", cmd)
	reordered := cmd
	reordered.Payload = json.RawMessage(`{"variables":{"tag":"msg","count":9.0},"correlationKey":"order-42","messageName":"Order delivered"}`)
	if replay := accept(t, h.ctx, h.engine, "key", reordered); replay != r {
		t.Fatalf("pending replay = %+v, want %+v", replay, r)
	}
	_, err := h.engine.Accept(h.ctx, "key", correlate(messageName, messageKey, `{"count":99}`))
	wantError(t, err, 409, "IDEMPOTENCY_CONFLICT")

	drain(t, h.harness, h.runner)
	h.resumed(t, r, wait)
	if replay := accept(t, h.ctx, h.engine, "key", cmd); replay.OperationID != r.OperationID || replay.Status != "SUCCEEDED" {
		t.Fatalf("terminal replay = %+v, want successful original %s", replay, r.OperationID)
	}
	runOnce(t, h.ctx, h.runner, false)
	end := checkInstance(t, h.ctx, h.engine, wait.InstanceID, wait.Revision+3, "COMPLETED")
	requireRepairVariables(t, end, `{"orderId":"42","count":10,"tag":"msg"}`)
	requireHistoryAppend(t, history, h.history(t, end), "STEP", "STEP", "COMPLETED")
}

func testFrozenSubscription(t *testing.T, h *correlationHarness) {
	h.publish(t, "publish", 1, correlationFixture(t, "freeze.bpmn"), correlationForm)
	wait := h.wait(t, "start", `{"orderId":"42","amount":"bad"}`)
	// The sibling user task holds off the script error until the catch is parked.
	gate := firstOpenTask(t, h.ctx, h.engine, wait.InstanceID)
	completeGate := h.submit(t, "release-gate", complete(gate.TaskID, `{}`))
	drain(t, h.harness, h.runner)
	success[repairResult](t, h.ctx, h.engine, completeGate)
	frozen := getRepairInstance(t, h.harness, h.engine, wait.InstanceID)
	requireAmountIncident(t, frozen)
	frozenHistory := h.history(t, frozen)
	cmd := correlate(messageName, messageKey, `{"received":true}`)
	r := h.submit(t, "frozen-match", cmd)
	drain(t, h.harness, h.runner)
	failed(t, h.ctx, h.engine, r, "INSTANCE_IN_INCIDENT")
	h.unchanged(t, frozen, frozenHistory)

	edit := h.submit(t, "edit", editRepair(frozen.InstanceID, frozen.Revision, `{"amount":41}`, `[]`))
	runOnce(t, h.ctx, h.runner, true)
	requireRepairResult(t, h.harness, h.engine, edit, frozen.InstanceID, frozen.Revision+1)
	retry := h.submit(t, "retry", retryRepair(frozen.InstanceID, frozen.Revision+1))
	drain(t, h.harness, h.runner)
	requireRepairResult(t, h.harness, h.engine, retry, frozen.InstanceID, frozen.Revision+2)
	repaired := getRepairInstance(t, h.harness, h.engine, frozen.InstanceID)
	if repaired.Status != "RUNNING" || repaired.Incident != nil {
		t.Fatalf("expected repaired instance to wait for its original message: %+v", repaired)
	}
	requireRepairVariables(t, repaired, `{"orderId":"42","amount":41,"sum":42}`)

	fresh := h.submit(t, "after-retry", cmd)
	drain(t, h.harness, h.runner)
	h.resumed(t, fresh, repaired)
	end := getRepairInstance(t, h.harness, h.engine, frozen.InstanceID)
	if end.Status != "COMPLETED" {
		t.Fatalf("expected the original subscription to resume the repaired instance: %+v", end)
	}
	requireRepairVariables(t, end, `{"orderId":"42","amount":41,"sum":42,"received":true}`)
	failed(t, h.ctx, h.engine, r, "INSTANCE_IN_INCIDENT")
}

func testConcurrentCorrelation(t *testing.T, h *correlationHarness) {
	h.publish(t, "publish", 1, correlationFixture(t, "wait.bpmn"))
	wait := h.wait(t, "start", initialOrder)
	history := h.history(t, wait)
	a := h.submit(t, "match-a", correlate(messageName, messageKey, `{"winner":"a","fromA":true}`))
	b := h.submit(t, "match-b", correlate(messageName, messageKey, `{"winner":"b","fromB":true}`))
	runCompetingRepairs(t, h.harness, h.engine, h.store, a, b)
	winner, loser, vars := a, b, `{"orderId":"42","count":1,"winner":"a","fromA":true}`
	op, err := h.engine.GetOperation(h.ctx, a.OperationID)
	must(t, err)
	if op.Status != "SUCCEEDED" {
		winner, loser, vars = b, a, `{"orderId":"42","count":1,"winner":"b","fromB":true}`
	}
	h.resumed(t, winner, wait)
	failed(t, h.ctx, h.engine, loser, "NO_SUBSCRIPTION")
	drain(t, h.harness, h.runner)
	end := checkInstance(t, h.ctx, h.engine, wait.InstanceID, wait.Revision+3, "COMPLETED")
	requireRepairVariables(t, end, vars)
	requireHistoryAppend(t, history, h.history(t, end), "STEP", "STEP", "COMPLETED")
}

func testSubscriptionReuse(t *testing.T, h *correlationHarness) {
	source := strings.Replace(correlationFixture(t, "wait.bpmn"), `<bpmn:endEvent id="end"/>`, `<bpmn:userTask id="hold">
		<bpmn:extensionElements><zeebe:userTask/><zeebe:formDefinition formId="form"/></bpmn:extensionElements>
		</bpmn:userTask><bpmn:endEvent id="end"/><bpmn:sequenceFlow id="hold-end" sourceRef="hold" targetRef="end"/>`, 1)
	source = strings.Replace(source, `sourceRef="increment" targetRef="end"`, `sourceRef="increment" targetRef="hold"`, 1)
	h.publish(t, "publish", 1, source, correlationForm)
	first := h.wait(t, "start-first", initialOrder)
	r := h.submit(t, "first-message", correlate(messageName, messageKey, `{"marker":"first"}`))
	drain(t, h.harness, h.runner)
	h.resumed(t, r, first)
	parked := getRepairInstance(t, h.harness, h.engine, first.InstanceID)
	if task := firstOpenTask(t, h.ctx, h.engine, first.InstanceID); parked.Status != "RUNNING" || task.ElementID != "hold" {
		t.Fatalf("first instance did not reach the post-message wait: instance=%+v task=%+v", parked, task)
	}
	history := h.history(t, parked)
	requireRepairVariables(t, parked, `{"orderId":"42","count":1,"marker":"first"}`)
	h.noMatch(t, "already-consumed", correlate(messageName, messageKey, `{"marker":"late"}`))

	// The pair is available even though the first instance has not completed.
	second := h.wait(t, "start-second", initialOrder)
	r = h.submit(t, "second-message", correlate(messageName, messageKey, `{"marker":"second"}`))
	drain(t, h.harness, h.runner)
	h.resumed(t, r, second)
	requireRepairVariables(t, checkInstance(t, h.ctx, h.engine, second.InstanceID, second.Revision+3, "RUNNING"), `{"orderId":"42","count":1,"marker":"second"}`)
	h.unchanged(t, parked, history)
}

func testInvalidSubscriptionKeys(t *testing.T, h *correlationHarness) {
	base := correlationFixture(t, "wait.bpmn")
	h.publish(t, "publish-expression", 1, base)
	bad := h.start(t, "expression-error", `{"orderId":17,"count":0}`)
	if bad.Status != "INCIDENT" || bad.Incident == nil || bad.Incident.ElementID != "catch" || bad.Incident.Code != "EVALUATION_ERROR" {
		t.Fatalf("mixed-type key evaluation did not incident at catch: %+v", bad)
	}
	history := h.history(t, bad)
	h.noMatch(t, "not-coerced-by-expression", correlate(messageName, "order-17", `{}`))
	h.unchanged(t, bad, history)

	h.publish(t, "publish-simple-key", 2, strings.Replace(base, `= &quot;order-&quot; + orderId`, `= orderId`, 1))
	for _, tc := range []struct{ name, raw, probe string }{
		{"number", `17`, "17"}, {"empty", `""`, "order-"}, {"null", `null`, "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vars := `{"orderId":` + tc.raw + `,"count":0}`
			in := h.start(t, tc.name+"-first", vars)
			repeated := h.start(t, tc.name+"-second", vars)
			// An empty key cannot be sent by a producer. Independent invalid entries
			// must not reserve it or collide with each other as an active pair.
			for _, invalid := range []application.Instance{in, repeated} {
				if invalid.Status != "INCIDENT" || invalid.Incident == nil || invalid.Incident.ElementID != "catch" || invalid.Incident.Code == "AMBIGUOUS_SUBSCRIPTION" {
					t.Fatalf("expected invalid-key incident without an active subscription: %+v", invalid)
				}
				requireRepairVariables(t, invalid, vars)
			}
			history := h.history(t, in)
			h.noMatch(t, tc.name+"-probe", correlate(messageName, tc.probe, `{"count":50}`))
			h.unchanged(t, in, history)
		})
	}
}

func testPinnedSubscription(t *testing.T, h *correlationHarness) {
	base := correlationFixture(t, "wait.bpmn")
	h.publish(t, "publish-v1", 1, base)
	old := h.wait(t, "start-v1", initialOrder)
	v2 := strings.NewReplacer(messageName, "Order delivered v2", `count + 1`, `count + 100`).Replace(base)
	h.publish(t, "publish-v2", 2, v2)
	newer := h.wait(t, "start-v2", initialOrder)
	if old.Version != 1 || newer.Version != 2 {
		t.Fatalf("v1/v2 waits have incorrect pins: %d / %d", old.Version, newer.Version)
	}
	newHistory := h.history(t, newer)

	first := h.submit(t, "old-message", correlate(messageName, messageKey, `{}`))
	drain(t, h.harness, h.runner)
	h.resumed(t, first, old)
	end := checkInstance(t, h.ctx, h.engine, old.InstanceID, old.Revision+3, "COMPLETED")
	if end.Version != 1 {
		t.Fatalf("correlation repinned v1 instance: %+v", end)
	}
	requireRepairVariables(t, end, `{"orderId":"42","count":1}`)
	h.unchanged(t, newer, newHistory)

	second := h.submit(t, "new-message", correlate("Order delivered v2", messageKey, `{}`))
	drain(t, h.harness, h.runner)
	h.resumed(t, second, newer)
	requireRepairVariables(t, checkInstance(t, h.ctx, h.engine, newer.InstanceID, newer.Revision+3, "COMPLETED"), `{"orderId":"42","count":100}`)
}
