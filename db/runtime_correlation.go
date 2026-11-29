package db

import (
	"errors"
	"fmt"

	"github.com/ssge/workflow/db/store"
	"gorm.io/gorm/clause"
)

func (tx *runtimeTx) InsertMessageSubscription(in store.NewMessageSubscription) error {
	if in.MessageName == "" || in.CorrelationKey == "" {
		return fmt.Errorf("%w: subscription requires a message name and correlation key", store.ErrInvalidArgument)
	}
	// Without a conflict target, both backends treat the partial unique index
	// as an arbiter. PostgreSQL waits for a concurrent inserter of the pair.
	q := tx.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&MessageSubscription{
		ActivationID: in.ActivationID, InstanceID: in.InstanceID, ElementID: in.ElementID,
		MessageName: in.MessageName, CorrelationKey: in.CorrelationKey, CreatedAt: in.CreatedAt,
	})
	err := tx.changed(q, store.ErrConflict)
	if !errors.Is(err, store.ErrConflict) || q.Error != nil {
		return err
	}
	var active MessageSubscription
	found := tx.db.Select("activation_id").
		Where("message_name = ? AND correlation_key = ? AND state = ?", in.MessageName, in.CorrelationKey, store.SubscriptionActive).
		Limit(1).Find(&active)
	if found.Error != nil {
		return storeError(found.Error)
	}
	if found.RowsAffected == 1 && active.ActivationID != in.ActivationID {
		return store.ErrDuplicateSubscription
	}
	return err
}

func (tx *runtimeTx) FindActiveSubscription(name, key string) (store.MessageSubscription, error) {
	var row MessageSubscription
	err := tx.lock(tx.db, "").
		Take(&row, "message_name = ? AND correlation_key = ? AND state = ?", name, key, store.SubscriptionActive).Error
	return subscriptionValue(row), storeError(err)
}

func subscriptionValue(row MessageSubscription) store.MessageSubscription {
	return store.MessageSubscription{
		NewMessageSubscription: store.NewMessageSubscription{
			ActivationID: row.ActivationID, InstanceID: row.InstanceID, ElementID: row.ElementID,
			MessageName: row.MessageName, CorrelationKey: row.CorrelationKey, CreatedAt: row.CreatedAt,
		},
		State: store.SubscriptionState(row.State),
	}
}

func (tx *runtimeTx) CloseMessageSubscription(id string, next store.SubscriptionState) error {
	if next != store.SubscriptionConsumed && next != store.SubscriptionCancelled {
		return fmt.Errorf("%w: invalid terminal subscription state", store.ErrInvalidArgument)
	}
	q := tx.db.Model(&MessageSubscription{}).Where("activation_id = ? AND state = ?", id, store.SubscriptionActive).
		Update("state", next)
	return tx.changed(q, store.ErrConflict)
}

func (tx *runtimeTx) CancelInstanceSubscriptions(instanceID string) error {
	return tx.write(tx.db.Model(&MessageSubscription{}).Where("instance_id = ? AND state = ?", instanceID, store.SubscriptionActive).
		Update("state", store.SubscriptionCancelled))
}
