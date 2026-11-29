package engine

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ssge/workflow/db/store"
	"github.com/ssge/workflow/internal/application"
	"github.com/ssge/workflow/internal/evaluator"
)

type repairResult struct {
	InstanceID string `json:"instanceId"`
	Revision   int64  `json:"revision"`
}

// repair applies EditVariables or RetryIncident. Lifecycle is checked before
// the revision: a terminal instance cannot be repaired at any revision.
func (e *Engine) repair(tx store.Tx, command store.Command) (*store.Outcome, error) {
	var target struct {
		InstanceID string `json:"instanceId"`
	}
	if err := json.Unmarshal([]byte(command.Target), &target); err != nil {
		return nil, err
	}
	payload, err := evaluator.ParseVariables(json.RawMessage(command.Payload))
	if err != nil {
		return nil, err
	}
	kind := application.CommandKind(command.Kind)
	request, err := application.ParseRepair(kind, payload)
	if err != nil {
		return nil, fmt.Errorf("admitted %s payload: %w", kind, err)
	}
	instance, err := tx.GetInstanceForUpdate(target.InstanceID)
	if errors.Is(err, store.ErrNotFound) {
		return failure("NOT_FOUND", "instance not found", nil)
	}
	if err != nil {
		return nil, err
	}
	switch {
	case kind == application.EditVariables && instance.Status != store.InstanceRunning && instance.Status != store.InstanceIncident:
		return failure("INVALID_STATE", "only a running instance or one in incident can be edited", nil)
	case kind == application.RetryIncident && instance.Status != store.InstanceIncident:
		return failure("INVALID_STATE", "only an instance in incident can be retried", nil)
	case instance.Revision != request.ExpectedRevision:
		return detailedFailure("REVISION_CONFLICT", "instance revision has changed",
			map[string]any{"currentRevision": instance.Revision})
	}
	change := store.InstanceChange{
		ID: instance.ID, ExpectedRevision: instance.Revision, Status: instance.Status, Variables: instance.Variables,
		Entry: store.JournalEntry{AtMS: e.clock.Now().UnixMilli()},
	}
	if kind == application.EditVariables {
		vars, err := evaluator.ParseVariables(json.RawMessage(instance.Variables))
		if err != nil {
			return nil, err
		}
		for name, value := range request.Set {
			vars[name] = value
		}
		for _, name := range request.Unset {
			delete(vars, name)
		}
		if change.Variables, err = marshalVariables(vars); err != nil {
			return nil, err
		}
		change.Entry.Kind = store.TransitionVariablesEdited
		if err := tx.ChangeInstance(change); err != nil {
			return nil, err
		}
	} else {
		incident, err := tx.GetCurrentIncident(instance.ID)
		if err != nil {
			return nil, err
		}
		change.Status = store.InstanceRunning
		change.Entry.Kind, change.Entry.ElementID = store.TransitionIncidentRetried, &incident.ElementID
		if err := tx.ChangeInstance(change); err != nil {
			return nil, err
		}
		// Requeue the failed transition and any work frozen after it was
		// claimed. Unclaimed work, including overdue timers, was only skipped
		// by claims; all of it becomes claimable with its original ready time.
		if err := tx.UnblockInstanceWork(instance.ID); err != nil {
			return nil, err
		}
	}
	out, err := encodeObject(repairResult{InstanceID: instance.ID, Revision: instance.Revision + 1})
	if err != nil {
		return nil, err
	}
	return &store.Outcome{Result: &out}, nil
}
