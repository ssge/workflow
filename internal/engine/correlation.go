package engine

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ssge/workflow/db/store"
	"github.com/ssge/workflow/internal/application"
	"github.com/ssge/workflow/internal/evaluator"
	"github.com/ssge/workflow/internal/model"
)

// subscribe parks a message catch: it evaluates the correlation key and
// stores the single ACTIVE subscription for (message name, key). Failures
// roll back the step, so an incident never leaves a subscription behind and
// a retry re-attempts it.
func subscribe(tx store.Tx, plan *model.Plan, node model.Node, in store.Instance, visit store.Activation, change store.InstanceChange) error {
	message, ok := plan.Message(node.MessageRef)
	if !ok {
		return fmt.Errorf("message %q is absent from pinned plan %v", node.MessageRef, in.Ref)
	}
	vars, err := evaluator.ParseVariables(json.RawMessage(in.Variables))
	if err != nil {
		return err
	}
	value, err := eval(plan, message.CorrelationKey, vars, node.ID, in.Revision)
	if err != nil {
		return err
	}
	key, ok := value.(string)
	if !ok || key == "" {
		return executionFailure{code: "EVALUATION_ERROR", elementID: node.ID, revision: in.Revision,
			message: "correlation key did not evaluate to a non-empty string"}
	}
	err = tx.InsertMessageSubscription(store.NewMessageSubscription{
		ActivationID: visit.ID, InstanceID: in.ID, ElementID: node.ID,
		MessageName: message.Name, CorrelationKey: key, CreatedAt: change.Entry.AtMS,
	})
	if errors.Is(err, store.ErrDuplicateSubscription) {
		return executionFailure{code: "AMBIGUOUS_SUBSCRIPTION", elementID: node.ID, revision: in.Revision,
			message: fmt.Sprintf("another wait is subscribed to message %q with this correlation key", message.Name)}
	}
	if err != nil {
		return err
	}
	if err := tx.SetActivationState(visit.ID, store.ActivationReady, store.ActivationWaiting); err != nil {
		return err
	}
	return tx.ChangeInstance(change)
}

// correlate matches at apply time: it consumes the single ACTIVE
// subscription, merges root writes and resumes the token in one transaction.
func (e *Engine) correlate(tx store.Tx, command store.Command) (*store.Outcome, error) {
	payload, err := evaluator.ParseVariables(json.RawMessage(command.Payload))
	if err != nil {
		return nil, err
	}
	message, err := application.ParseCorrelation(payload)
	if err != nil {
		return nil, err
	}
	subscription, err := tx.FindActiveSubscription(message.MessageName, message.CorrelationKey)
	if errors.Is(err, store.ErrNotFound) {
		return failure("NO_SUBSCRIPTION", "no wait is subscribed to this message and correlation key", nil)
	}
	if err != nil {
		return nil, err
	}
	instance, err := tx.GetInstanceForUpdate(subscription.InstanceID)
	if err != nil {
		return nil, err
	}
	if instance.Status == store.InstanceIncident {
		return failure("INSTANCE_IN_INCIDENT", "instance is frozen by an incident", nil)
	}
	activation, err := tx.GetActivation(subscription.ActivationID)
	if err != nil {
		return nil, err
	}
	if instance.Status != store.InstanceRunning || activation.State != store.ActivationWaiting {
		return nil, fmt.Errorf("active subscription %q has no waiting activation in a running instance", subscription.ActivationID)
	}
	plan, err := loadPlan(tx, instance.Ref)
	if err != nil {
		return nil, err
	}
	node, ok := plan.Node(subscription.ElementID)
	if !ok || node.Kind != model.IntermediateCatchEvent || node.ID != activation.ElementID {
		return nil, fmt.Errorf("subscription activation %q is not a message catch", activation.ID)
	}
	vars, err := evaluator.ParseVariables(json.RawMessage(instance.Variables))
	if err != nil {
		return nil, err
	}
	for name, value := range message.Variables {
		vars[name] = value
	}
	updated, err := marshalVariables(vars)
	if err != nil {
		return nil, err
	}
	if err := tx.CloseMessageSubscription(activation.ID, store.SubscriptionConsumed); err != nil {
		return nil, err
	}
	if err := tx.SetActivationState(activation.ID, store.ActivationWaiting, store.ActivationConsumed); err != nil {
		return nil, err
	}
	branch, err := tx.GetBranchActivation(activation.ID)
	if errors.Is(err, store.ErrNotFound) {
		branch = store.BranchActivation{}
	} else if err != nil {
		return nil, err
	}
	next, err := nextTarget(plan, node)
	if err != nil {
		return nil, err
	}
	now := e.clock.Now().UnixMilli()
	element := node.ID
	if err := tx.ChangeInstance(store.InstanceChange{
		ID: instance.ID, ExpectedRevision: instance.Revision, Status: store.InstanceRunning, Variables: updated,
		Entry: store.JournalEntry{Kind: store.TransitionStep, ElementID: &element, AtMS: now},
	}); err != nil {
		return nil, err
	}
	if _, err := enqueueToken(tx, instance.ID, activation.TokenID, next, now, branchPointer(branch)); err != nil {
		return nil, err
	}
	out, err := encodeObject(repairResult{InstanceID: instance.ID, Revision: instance.Revision + 1})
	if err != nil {
		return nil, err
	}
	return &store.Outcome{Result: &out}, nil
}
