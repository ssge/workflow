package db

import (
	"fmt"

	"github.com/ssge/workflow/db/store"
)

func (tx *runtimeTx) GetInstanceForUpdate(id string) (store.Instance, error) {
	var row Instance
	err := tx.lock(tx.db, "").Take(&row, "instance_id = ?", id).Error
	return instanceValue(row), storeError(err)
}

func (tx *runtimeTx) GetCurrentIncident(instanceID string) (store.Incident, error) {
	var row Incident
	err := tx.db.Where("instance_id = ?", instanceID).Order("revision DESC").Take(&row).Error
	return incidentValue(row), storeError(err)
}

func incidentValue(row Incident) store.Incident {
	return store.Incident{
		InstanceID: row.InstanceID, Revision: row.Revision, WorkID: row.WorkID, ElementID: row.ElementID,
		Code: row.Code, Message: row.Message, RetryInput: store.Object(row.RetryInput),
	}
}

func (tx *runtimeTx) UnblockInstanceWork(instanceID string) error {
	q := tx.db.Model(&WorkItem{}).Where("instance_id = ? AND state = ?", instanceID, "BLOCKED").Update("state", "READY")
	if err := tx.write(q); err != nil {
		return err
	}
	if q.RowsAffected == 0 {
		return store.ErrConflict
	}
	return nil
}

func (tx *runtimeTx) ListInstances(query store.InstanceQuery) ([]store.Instance, error) {
	if query.Limit <= 0 || query.Version < 0 {
		return nil, fmt.Errorf("%w: instance query requires a positive limit", store.ErrInvalidArgument)
	}
	q := tx.db.Model(&Instance{}).
		Select("instance_id", "process_key", "version", "status", "revision", "created_at", "ended_at")
	if query.ProcessKey != "" {
		q = q.Where("process_key = ?", query.ProcessKey)
	}
	if query.Version != 0 {
		q = q.Where("version = ?", query.Version)
	}
	if query.Status != "" {
		q = q.Where("status = ?", query.Status)
	}
	if query.AfterCreatedAt != nil {
		q = q.Where("(created_at > ?) OR (created_at = ? AND instance_id > ?)", *query.AfterCreatedAt, *query.AfterCreatedAt, query.AfterID)
	}
	var rows []Instance
	if err := q.Order("created_at ASC, instance_id ASC").Limit(query.Limit).Find(&rows).Error; err != nil {
		return nil, storeError(err)
	}
	out := make([]store.Instance, 0, len(rows))
	for _, row := range rows {
		value := instanceValue(row)
		value.Variables = ""
		out = append(out, value)
	}
	return out, nil
}

func (tx *runtimeTx) ListTransitions(instanceID string, afterRevision int64, limit int) ([]store.Transition, error) {
	if afterRevision < 0 || limit <= 0 {
		return nil, fmt.Errorf("%w: expected nonnegative afterRevision and positive limit", store.ErrInvalidArgument)
	}
	var rows []Transition
	err := tx.db.Where("instance_id = ? AND revision > ?", instanceID, afterRevision).
		Order("revision ASC").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, storeError(err)
	}
	out := make([]store.Transition, 0, len(rows))
	for _, row := range rows {
		out = append(out, store.Transition{
			InstanceID: row.InstanceID, Revision: row.Revision,
			JournalEntry: store.JournalEntry{Kind: store.TransitionKind(row.Kind), ElementID: row.ElementID, AtMS: row.AtMS},
		})
	}
	return out, nil
}
