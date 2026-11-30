package release1

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	p8IntakeElement = "Activity_Intake"
	p8ReviewElement = "Activity_Review"
	p9TaskElement   = "Activity_Approve"
	p10TaskElement  = "Activity_Capture"
)

func P7AutomatedPathScenario() Scenario {
	return generatedScenario("P7-automated-path", []Capability{
		CapabilityDeployment, CapabilityStart, CapabilityInstanceQuery,
	}, runP7)
}

func P8SequentialHandoffScenario() Scenario {
	return generatedScenario("P8-sequential-handoff", []Capability{
		CapabilityDeployment, CapabilityStart, CapabilityTaskQuery, CapabilityFormRead,
		CapabilityTaskSubmit, CapabilityInstanceQuery,
	}, runP8)
}

func P9ApprovalRoutingScenario() Scenario {
	return generatedScenario("P9-approval-routing", []Capability{
		CapabilityDeployment, CapabilityStart, CapabilityTaskQuery,
		CapabilityTaskSubmit, CapabilityInstanceQuery,
	}, runP9)
}

func P10InstanceIsolationScenario() Scenario {
	scenario := generatedScenario("P10-instance-isolation", []Capability{
		CapabilityDeployment, CapabilityStart, CapabilityTaskQuery,
		CapabilityFormRead, CapabilityTaskSubmit, CapabilityInstanceQuery,
	}, runP10)
	scenario.OptionalCapabilities = []Capability{CapabilityResolvedForm}
	return scenario
}

func runP7(ctx context.Context, e *fixtureExecution) error {
	processKey, err := UniqueProcessKey()
	if err != nil {
		return err
	}
	files, err := automatedPathFiles(processKey)
	if err != nil {
		return err
	}
	if err := e.deploy(ctx, files); err != nil {
		return err
	}
	for _, test := range []struct {
		amount int
		route  string
	}{
		{amount: 1, route: "low"},
		{amount: 8, route: "high"},
	} {
		instance, err := e.start(ctx, map[string]any{"amount": test.amount})
		if err != nil {
			return err
		}
		final, err := e.await(ctx, instance, func(snapshot Snapshot) bool { return snapshot.State == "COMPLETED" })
		if err != nil {
			return err
		}
		if !numberEquals(final.Variables["base"], test.amount) ||
			!numberEquals(final.Variables["score"], test.amount+1) ||
			!numberEquals(final.Variables["adjusted"], test.amount+2) {
			return fmt.Errorf("automated mapping/script chain produced unexpected values: %v", final.Variables)
		}
		if final.Variables["route"] != test.route || final.Variables["marker"] != test.route {
			return fmt.Errorf("automated route = %v, marker = %v, want %q", final.Variables["route"], final.Variables["marker"], test.route)
		}
		if err := e.noOpenTasksFor(ctx, instance, ""); err != nil {
			return err
		}
	}
	return nil
}

func runP8(ctx context.Context, e *fixtureExecution) error {
	processKey, err := UniqueProcessKey()
	if err != nil {
		return err
	}
	files, err := sequentialHandoffFiles(processKey)
	if err != nil {
		return err
	}
	if err := e.deploy(ctx, files); err != nil {
		return err
	}
	instance, err := e.start(ctx, map[string]any{"amount": "7", "retained": "original"})
	if err != nil {
		return err
	}
	intake, err := e.taskForElement(ctx, instance, p8IntakeElement)
	if err != nil {
		return err
	}
	if err := e.submit(ctx, intake, map[string]string{"request": "new-order"}); err != nil {
		return err
	}
	review, err := e.taskForElement(ctx, instance, p8ReviewElement)
	if err != nil {
		return err
	}
	if intake.ID == review.ID {
		return fmt.Errorf("sequential task activations reused handle %q", intake.ID)
	}
	form, err := e.driver.ReadForm(ctx, review)
	if err != nil {
		return fmt.Errorf("read review form: %w", err)
	}
	encoded, err := json.Marshal(form)
	if err != nil {
		return fmt.Errorf("encode review form: %w", err)
	}
	if !strings.Contains(string(encoded), "approval") {
		return fmt.Errorf("review task exposed the wrong form: %s", encoded)
	}
	if err := e.submit(ctx, review, map[string]string{"approval": "yes"}); err != nil {
		return err
	}
	final, err := e.await(ctx, instance, func(snapshot Snapshot) bool { return snapshot.State == "COMPLETED" })
	if err != nil {
		return err
	}
	want := "new-order-yes-7-original"
	if final.Variables["summary"] != want {
		return fmt.Errorf("sequential handoff summary = %v, want %q; variables=%v", final.Variables["summary"], want, final.Variables)
	}
	return e.noOpenTasksFor(ctx, instance, "")
}

func runP9(ctx context.Context, e *fixtureExecution) error {
	processKey, err := UniqueProcessKey()
	if err != nil {
		return err
	}
	files, err := approvalRoutingFiles(processKey)
	if err != nil {
		return err
	}
	if err := e.deploy(ctx, files); err != nil {
		return err
	}
	for _, test := range []struct {
		name   string
		fields map[string]string
		marker string
	}{
		{name: "approve-first", fields: map[string]string{"category": "approve"}, marker: "approved"},
		{name: "reject-second", fields: map[string]string{"category": "reject"}, marker: "rejected"},
		{name: "broad-review", fields: map[string]string{"category": "review"}, marker: "review"},
		{name: "default-omitted", fields: map[string]string{}, marker: "default"},
	} {
		instance, err := e.start(ctx, map[string]any{"caseName": test.name})
		if err != nil {
			return err
		}
		task, err := e.taskForElement(ctx, instance, p9TaskElement)
		if err != nil {
			return err
		}
		if err := e.submit(ctx, task, test.fields); err != nil {
			return err
		}
		final, err := e.await(ctx, instance, func(snapshot Snapshot) bool { return snapshot.State == "COMPLETED" })
		if err != nil {
			return err
		}
		if final.Variables["marker"] != test.marker {
			return fmt.Errorf("%s selected marker %v, want %q", test.name, final.Variables["marker"], test.marker)
		}
	}
	return nil
}

func runP10(ctx context.Context, e *fixtureExecution) error {
	processKey, err := UniqueProcessKey()
	if err != nil {
		return err
	}
	files, err := instanceIsolationFiles(processKey)
	if err != nil {
		return err
	}
	if err := e.deploy(ctx, files); err != nil {
		return err
	}
	type pending struct {
		instance Instance
		task     Task
		seed     string
		payload  string
	}
	pendingRuns := make([]pending, 0, 3)
	for _, seed := range []string{"alpha", "beta", "gamma"} {
		instance, err := e.start(ctx, map[string]any{"seed": seed})
		if err != nil {
			return err
		}
		task, err := e.taskForElement(ctx, instance, p10TaskElement)
		if err != nil {
			return err
		}
		form, err := e.driver.ReadForm(ctx, task)
		if err != nil {
			return fmt.Errorf("read isolation form: %w", err)
		}
		encoded, err := json.Marshal(form)
		if err != nil {
			return fmt.Errorf("encode isolation form: %w", err)
		}
		if e.driver.Capabilities()[CapabilityResolvedForm] &&
			!strings.Contains(string(encoded), "Instance: "+seed) {
			return fmt.Errorf("task %s exposed another instance's form: %s", task.ID, encoded)
		}
		for _, prior := range pendingRuns {
			if prior.task.ID == task.ID {
				return fmt.Errorf("instances reused task handle %q", task.ID)
			}
		}
		pendingRuns = append(pendingRuns, pending{instance: instance, task: task, seed: seed})
	}
	for i := len(pendingRuns) - 1; i >= 0; i-- {
		current := pendingRuns[i]
		current.payload = current.seed + "-payload"
		if err := e.submit(ctx, current.task, map[string]string{"payload": current.payload}); err != nil {
			return err
		}
		final, err := e.await(ctx, current.instance, func(snapshot Snapshot) bool { return snapshot.State == "COMPLETED" })
		if err != nil {
			return err
		}
		want := current.seed + "-" + current.payload
		if final.Variables["result"] != want {
			return fmt.Errorf("instance %s result = %v, want %q; variables=%v",
				current.instance.ID, final.Variables["result"], want, final.Variables)
		}
	}
	return nil
}

func automatedPathFiles(processKey string) ([]File, error) {
	return fixtureFilesFrom("p7", processKey)
}

func sequentialHandoffFiles(processKey string) ([]File, error) {
	return fixtureFilesFrom("p8", processKey)
}

func approvalRoutingFiles(processKey string) ([]File, error) {
	return fixtureFilesFrom("p9", processKey)
}

func instanceIsolationFiles(processKey string) ([]File, error) {
	return fixtureFilesFrom("p10", processKey)
}
