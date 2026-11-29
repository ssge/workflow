package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/ssge/workflow/db/store"
	"gorm.io/gorm"
)

var errSnapshotDone = errors.New("read snapshot complete")

// ReadSnapshot always rolls back, so a read can never commit an effect.
func (s *runtimeStore) ReadSnapshot(ctx context.Context, fn func(store.Tx) error) error {
	var opts *sql.TxOptions
	if s.db.Dialector.Name() == "postgres" {
		// READ COMMITTED takes a new snapshot per statement; one snapshot
		// for the transaction keeps multi-statement reads consistent.
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	err := s.db.WithContext(ctx).Transaction(func(db *gorm.DB) error {
		tx := &runtimeTx{db: db}
		if err := fn(tx); err != nil {
			return err
		}
		if tx.writeErr != nil {
			return tx.writeErr
		}
		return errSnapshotDone
	}, opts)
	if errors.Is(err, errSnapshotDone) {
		return nil
	}
	return storeError(err)
}

// byteOrder compares text by bytes on both backends; SQLite's default BINARY
// collation already does.
func (tx *runtimeTx) byteOrder(column string) string {
	if tx.db.Dialector.Name() == "postgres" {
		return column + ` COLLATE "C"`
	}
	return column
}

// processName reads the compiled plan's process name without loading the plan.
func (tx *runtimeTx) processName(table string) string {
	if tx.db.Dialector.Name() == "postgres" {
		return "COALESCE(" + table + ".plan->>'processName', '')"
	}
	return "COALESCE(json_extract(" + table + ".plan, '$.processName'), '')"
}

func (tx *runtimeTx) ListCatalog(afterKey string, limit int) ([]store.CatalogEntry, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("%w: expected a positive limit", store.ErrInvalidArgument)
	}
	var rows []struct {
		ProcessKey  string
		Version     int64
		CreatedAt   int64
		ProcessName string
	}
	key := tx.byteOrder("heads.process_key")
	err := tx.db.Table("definition_heads AS heads").
		Select("heads.process_key, heads.version, definitions.created_at, "+tx.processName("definitions")+" AS process_name").
		Joins("JOIN definitions ON definitions.process_key = heads.process_key AND definitions.version = heads.version").
		Where(key+" > ?", afterKey).
		Order(key + " ASC").Limit(limit).Scan(&rows).Error
	if err != nil {
		return nil, storeError(err)
	}
	out := make([]store.CatalogEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, store.CatalogEntry{
			Head:        store.DefinitionRef{ProcessKey: row.ProcessKey, Version: row.Version},
			ProcessName: row.ProcessName, CreatedAt: row.CreatedAt,
		})
	}
	return out, nil
}

func (tx *runtimeTx) GetProcessName(ref store.DefinitionRef) (string, error) {
	var name string
	err := tx.db.Table("definitions").Select(tx.processName("definitions")).
		Where("process_key = ? AND version = ?", ref.ProcessKey, ref.Version).Row().Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", store.ErrNotFound
	}
	return name, storeError(err)
}

func (tx *runtimeTx) ListPinCounts(key string, versions []int64) ([]store.PinCount, error) {
	if len(versions) == 0 {
		return nil, nil
	}
	var out []store.PinCount
	err := tx.db.Model(&Instance{}).Select("version, status, COUNT(*) AS count").
		Where("process_key = ? AND version IN ?", key, versions).
		Group("version, status").Scan(&out).Error
	return out, storeError(err)
}

func (tx *runtimeTx) ListLivePositions(instanceID string) ([]store.LivePosition, error) {
	var out []store.LivePosition
	err := tx.db.Raw(`SELECT a.element_id, a.state,
	EXISTS (SELECT 1 FROM user_tasks t WHERE t.activation_id = a.activation_id AND t.status = 'OPEN') AS open_task,
	EXISTS (SELECT 1 FROM message_subscriptions s WHERE s.activation_id = a.activation_id AND s.state = 'ACTIVE') AS active_subscription,
	EXISTS (SELECT 1 FROM forks f JOIN join_arrivals j ON j.fork_id = f.fork_id
		WHERE f.instance_id = a.instance_id AND f.state = 'OPEN' AND j.activation_id = a.activation_id) AS parked_at_join
FROM activations a WHERE a.instance_id = ? AND a.state <> 'CONSUMED'`, instanceID).Scan(&out).Error
	return out, storeError(err)
}
