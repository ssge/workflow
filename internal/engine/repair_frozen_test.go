package engine_test

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/ssge/workflow/db/store"
	"github.com/ssge/workflow/internal/engine"
)

func TestRepairFrozenSiblingStep(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			dsn := os.Getenv("WORKFLOW_TEST_POSTGRES_DSN")
			if driver == "postgres" && dsn == "" {
				t.Skip("set WORKFLOW_TEST_POSTGRES_DSN to run PostgreSQL contracts")
			}
			h := newHarness(t, driver, dsn)
			sA, pool := h.connect(t)
			sB, _ := h.connect(t)
			e, b := engine.New(sA, h.clock), h.runner(t, sB, "B")
			publishForRepair(t, h, e, b, "publish", deploySource(t, frozenSiblingModel))
			startedReceipt := accept(t, h.ctx, e, "start", start(`{"processKey":"p","variables":{"amount":"bad"}}`))
			runOnce(t, h.ctx, b, true) // Start command.
			id := success[started](t, h.ctx, e, startedReceipt).ID
			runOnce(t, h.ctx, b, true) // Start event.
			runOnce(t, h.ctx, b, true) // Split creates both script steps.

			// Break the ready-time tie without relying on the random work IDs.
			result, err := pool.ExecContext(h.ctx, `UPDATE work_items SET ready_at = $1
				WHERE kind = 'STEP' AND state = 'READY' AND activation_id IN (
					SELECT activation_id FROM activations WHERE instance_id = $2 AND element_id = 'add'
				)`, h.clock.Now().Add(time.Millisecond).UnixMilli(), id)
			must(t, err)
			n, err := result.RowsAffected()
			must(t, err)
			if n != 1 {
				t.Fatalf("expected one ready add step after split, updated %d", n)
			}

			var incidentRevision int64
			a := h.runner(t, applyHook{Store: sA, before: func() {
				// A has claimed x, but has not opened its apply transaction yet.
				h.clock.Advance(time.Millisecond)
				runOnce(t, h.ctx, b, true)
				incident := getRepairInstance(t, h, e, id)
				requireAmountIncident(t, incident)
				incidentRevision = incident.Revision
			}}, "A")
			if _, err := a.RunOnce(h.ctx); err != nil && !errors.Is(err, store.ErrLeaseLost) && !errors.Is(err, store.ErrConflict) {
				t.Fatalf("apply x after sibling incident: %v", err)
			}
			frozen := checkInstance(t, h.ctx, e, id, incidentRevision, "INCIDENT")
			requireRepairVariables(t, frozen, `{"amount":"bad"}`)

			edit := accept(t, h.ctx, e, "edit", editRepair(id, frozen.Revision, `{"amount":41}`, `[]`))
			runOnce(t, h.ctx, b, true)
			requireRepairResult(t, h, e, edit, id, frozen.Revision+1)
			retry := accept(t, h.ctx, e, "retry", retryRepair(id, frozen.Revision+1))
			runOnce(t, h.ctx, b, true)
			requireRepairResult(t, h, e, retry, id, frozen.Revision+2)

			// Allow B to reclaim x if A's lease was left in place during the freeze.
			h.clock.Advance(lease)
			drain(t, h, b)
			final := getRepairInstance(t, h, e, id)
			if final.Status != "COMPLETED" {
				t.Fatalf("after incident retry and drain: status = %s, want COMPLETED; variables = %s", final.Status, final.Variables)
			}
			requireRepairVariables(t, final, `{"amount":41,"x":1,"y":42}`)
		})
	}
}

const frozenSiblingModel = `<definitions xmlns="http://www.omg.org/spec/BPMN/20100524/MODEL" xmlns:z="http://camunda.org/schema/zeebe/1.0">
  <process id="p" isExecutable="true">
    <startEvent id="begin"/>
    <parallelGateway id="split"/>
    <scriptTask id="x"><extensionElements><z:script expression="= 1" resultVariable="x"/></extensionElements></scriptTask>
    <scriptTask id="add"><extensionElements><z:script expression="= amount + 1" resultVariable="y"/></extensionElements></scriptTask>
    <parallelGateway id="join"/>
    <endEvent id="end"/>
    <sequenceFlow id="enter" sourceRef="begin" targetRef="split"/>
    <sequenceFlow id="split-x" sourceRef="split" targetRef="x"/>
    <sequenceFlow id="split-add" sourceRef="split" targetRef="add"/>
    <sequenceFlow id="x-join" sourceRef="x" targetRef="join"/>
    <sequenceFlow id="add-join" sourceRef="add" targetRef="join"/>
    <sequenceFlow id="exit" sourceRef="join" targetRef="end"/>
  </process>
</definitions>`
