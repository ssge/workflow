package engine_test

import (
	"os"
	"testing"

	"github.com/ssge/workflow/internal/engine"
)

// Retrying an AMBIGUOUS_SUBSCRIPTION incident re-attempts the subscription:
// it fails again while the pair is held and waits once the pair is free.
func TestAmbiguousSubscriptionRetry(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			dsn := os.Getenv("WORKFLOW_TEST_POSTGRES_DSN")
			if driver == "postgres" && dsn == "" {
				t.Skip("set WORKFLOW_TEST_POSTGRES_DSN to run PostgreSQL contracts")
			}
			base := newHarness(t, driver, dsn)
			s, _ := base.connect(t)
			h := &correlationHarness{base, s, engine.New(s, base.clock), base.runner(t, s, "correlation")}
			h.publish(t, "publish", 1, correlationFixture(t, "wait.bpmn"))
			first := h.wait(t, "start-first", initialOrder)
			second := h.start(t, "start-second", initialOrder)
			if second.Status != "INCIDENT" || second.Incident == nil || second.Incident.Code != "AMBIGUOUS_SUBSCRIPTION" {
				t.Fatalf("second wait = %+v, want AMBIGUOUS_SUBSCRIPTION", second)
			}

			held := h.submit(t, "retry-held", retryRepair(second.InstanceID, second.Revision))
			drain(t, h.harness, h.runner)
			requireRepairResult(t, h.harness, h.engine, held, second.InstanceID, second.Revision+1)
			again := checkInstance(t, h.ctx, h.engine, second.InstanceID, second.Revision+2, "INCIDENT")
			if again.Incident == nil || again.Incident.Code != "AMBIGUOUS_SUBSCRIPTION" || again.Incident.ElementID != "catch" {
				t.Fatalf("retry while the pair is held = %+v, want a new AMBIGUOUS_SUBSCRIPTION incident", again)
			}

			r := h.submit(t, "first-match", correlate(messageName, messageKey, `{}`))
			drain(t, h.harness, h.runner)
			h.resumed(t, r, first)

			freed := h.submit(t, "retry-freed", retryRepair(again.InstanceID, again.Revision))
			drain(t, h.harness, h.runner)
			requireRepairResult(t, h.harness, h.engine, freed, again.InstanceID, again.Revision+1)
			waiting := checkInstance(t, h.ctx, h.engine, again.InstanceID, again.Revision+2, "RUNNING")
			requireRepairVariables(t, waiting, initialOrder)

			r = h.submit(t, "second-match", correlate(messageName, messageKey, `{"count":5}`))
			drain(t, h.harness, h.runner)
			h.resumed(t, r, waiting)
			requireRepairVariables(t, checkInstance(t, h.ctx, h.engine, waiting.InstanceID, waiting.Revision+3, "COMPLETED"), `{"orderId":"42","count":6}`)
		})
	}
}
