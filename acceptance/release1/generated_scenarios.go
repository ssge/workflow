package release1

import (
	"context"
	"fmt"
	"strings"
)

const (
	p5LeftElement  = "Activity_Left"
	p5RightElement = "Activity_Right"
	p6TaskElement  = "Activity_Work"
)

func P5ParallelJoinScenario() Scenario {
	return generatedScenario("P5-parallel-join", []Capability{
		CapabilityDeployment, CapabilityStart, CapabilityTaskQuery,
		CapabilityTaskSubmit, CapabilityInstanceQuery,
	}, runP5)
}

func P6PinnedVersionScenario() Scenario {
	return generatedScenario("P6-pinned-version-path", []Capability{
		CapabilityDeployment, CapabilityStart, CapabilityTaskQuery,
		CapabilityTaskSubmit, CapabilityInstanceQuery,
	}, runP6)
}

func runP5(ctx context.Context, e *fixtureExecution) error {
	processKey, err := UniqueProcessKey()
	if err != nil {
		return err
	}
	files, err := parallelJoinFiles(processKey)
	if err != nil {
		return err
	}
	if err := e.deploy(ctx, files); err != nil {
		return err
	}

	for _, reverse := range []bool{false, true} {
		instance, err := e.start(ctx, map[string]any{"joined": 0})
		if err != nil {
			return err
		}
		tasks, err := e.tasks(ctx, instance, "", 2)
		if err != nil {
			return err
		}
		left, right, err := pickParallelTasks(tasks)
		if err != nil {
			return err
		}
		first, second := left, right
		firstField, secondField := "left", "right"
		firstValue, secondValue := "L", "R"
		if reverse {
			first, second = right, left
			firstField, secondField = "right", "left"
			firstValue, secondValue = "R", "L"
		}
		if err := e.submit(ctx, first, map[string]string{firstField: firstValue}); err != nil {
			return err
		}

		siblings, err := e.tasks(ctx, instance, "", 1)
		if err != nil {
			return err
		}
		if len(siblings) != 1 || siblings[0].ID != second.ID {
			return fmt.Errorf("expected branch sibling %q to remain open, got %+v", second.ID, siblings)
		}
		intermediate, err := e.await(ctx, instance, func(snapshot Snapshot) bool {
			return snapshot.State == "RUNNING" && numberEquals(snapshot.Variables["joined"], 0)
		})
		if err != nil {
			return err
		}
		if intermediate.Variables[firstField] != firstValue {
			return fmt.Errorf("first branch write %s=%q was not retained: %v", firstField, firstValue, intermediate.Variables)
		}
		if err := e.submit(ctx, second, map[string]string{secondField: secondValue}); err != nil {
			return err
		}
		final, err := e.await(ctx, instance, func(snapshot Snapshot) bool { return snapshot.State == "COMPLETED" })
		if err != nil {
			return err
		}
		if final.Variables["left"] != "L" || final.Variables["right"] != "R" {
			return fmt.Errorf("parallel branch writes were not both retained: %v", final.Variables)
		}
		if !numberEquals(final.Variables["joined"], 1) {
			return fmt.Errorf("parallel join successor ran an unexpected number of times: joined=%v", final.Variables["joined"])
		}
		if err := e.noOpenTasksFor(ctx, instance, ""); err != nil {
			return err
		}
	}
	return nil
}

func pickParallelTasks(tasks []Task) (Task, Task, error) {
	var left, right Task
	for _, task := range tasks {
		switch task.ElementID {
		case p5LeftElement:
			left = task
		case p5RightElement:
			right = task
		default:
			return Task{}, Task{}, fmt.Errorf("unexpected parallel task element %q", task.ElementID)
		}
	}
	if left.ID == "" || right.ID == "" || left.ID == right.ID {
		return Task{}, Task{}, fmt.Errorf("expected distinct left and right task activations, got %+v", tasks)
	}
	return left, right, nil
}

func runP6(ctx context.Context, e *fixtureExecution) error {
	processKey, err := UniqueProcessKey()
	if err != nil {
		return err
	}
	v1Files, v2Files, err := pinnedVersionFiles(processKey)
	if err != nil {
		return err
	}
	v1, err := e.driver.Deploy(ctx, v1Files)
	if err != nil {
		return fmt.Errorf("deploy v1 model bundle: %w", err)
	}
	e.definition = v1
	e.handles = append(e.handles, v1.Handle)

	oldInstance, err := e.start(ctx, map[string]any{})
	if err != nil {
		return err
	}
	oldTask, err := e.taskForElement(ctx, oldInstance, p6TaskElement)
	if err != nil {
		return err
	}

	v2, err := e.driver.Deploy(ctx, v2Files)
	if err != nil {
		return fmt.Errorf("deploy v2 model bundle: %w", err)
	}
	e.handles = append(e.handles, v2.Handle)
	if v1.Version == "" || v2.Version == "" || v1.Version == v2.Version {
		return fmt.Errorf("deployments did not produce distinct version handles: v1=%q v2=%q", v1.Version, v2.Version)
	}

	e.definition = v2
	newInstance, err := e.start(ctx, map[string]any{})
	if err != nil {
		return err
	}
	newTask, err := e.taskForElement(ctx, newInstance, p6TaskElement)
	if err != nil {
		return err
	}
	if oldTask.ID == newTask.ID {
		return fmt.Errorf("separate process versions reused task handle %q", oldTask.ID)
	}

	if err := e.submit(ctx, oldTask, map[string]string{"proceed": "continue"}); err != nil {
		return err
	}
	oldFinal, err := e.await(ctx, oldInstance, func(snapshot Snapshot) bool { return snapshot.State == "COMPLETED" })
	if err != nil {
		return err
	}
	if oldFinal.Definition.Version != v1.Version || oldInstance.Version != v1.Version {
		return fmt.Errorf("old instance lost its v1 pin: deploy=%q start=%q query=%q",
			v1.Version, oldInstance.Version, oldFinal.Definition.Version)
	}
	if oldFinal.Variables["marker"] != "old" {
		return fmt.Errorf("old instance used the wrong process path: marker=%v", oldFinal.Variables["marker"])
	}

	if err := e.submit(ctx, newTask, map[string]string{"proceed": "continue"}); err != nil {
		return err
	}
	newFinal, err := e.await(ctx, newInstance, func(snapshot Snapshot) bool { return snapshot.State == "COMPLETED" })
	if err != nil {
		return err
	}
	if newFinal.Definition.Version != v2.Version || newInstance.Version != v2.Version {
		return fmt.Errorf("new instance did not use v2: deploy=%q start=%q query=%q",
			v2.Version, newInstance.Version, newFinal.Definition.Version)
	}
	if newFinal.Variables["marker"] != "new" {
		return fmt.Errorf("new instance used the wrong process path: marker=%v", newFinal.Variables["marker"])
	}
	if err := e.noOpenTasksFor(ctx, oldInstance, p6TaskElement); err != nil {
		return err
	}
	return e.noOpenTasksFor(ctx, newInstance, p6TaskElement)
}

func (e *fixtureExecution) taskForElement(ctx context.Context, instance Instance, elementID string) (Task, error) {
	tasks, err := e.tasks(ctx, instance, elementID, 1)
	if err != nil {
		return Task{}, err
	}
	return tasks[0], nil
}

func parallelJoinFiles(processKey string) ([]File, error) {
	return fixtureFilesFrom("p5", processKey)
}

func pinnedVersionFiles(processKey string) ([]File, []File, error) {
	v1, err := fixtureFilesFrom("p6/v1", processKey)
	if err != nil {
		return nil, nil, err
	}
	v2, err := fixtureFilesFrom("p6/v2", processKey)
	if err != nil {
		return nil, nil, err
	}
	return v1, v2, nil
}

func generatedProcessID(files []File) (string, bool) {
	for _, file := range files {
		if !strings.HasSuffix(file.Name, ".bpmn") {
			continue
		}
		const marker = `<bpmn:process id="`
		start := strings.Index(file.Content, marker)
		if start < 0 {
			continue
		}
		start += len(marker)
		end := strings.IndexByte(file.Content[start:], '"')
		if end < 0 {
			continue
		}
		return file.Content[start : start+end], true
	}
	return "", false
}
