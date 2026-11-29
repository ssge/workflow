package db

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// Migration 5 snapshot: keyset order for instance listing.
type instanceCreationIndex struct {
	CreatedAt  int64  `gorm:"index:instances_by_creation,priority:1"`
	InstanceID string `gorm:"index:instances_by_creation,priority:2"`
}

func (instanceCreationIndex) TableName() string { return "instances" }

// widenedCheck replaces a shipped CHECK constraint with a strictly wider one.
type widenedCheck struct {
	table, name, before, after string
}

var repairChecks = []widenedCheck{
	{"operations", "chk_operations_kind",
		"kind IN ('Deploy','Start','CompleteTask')",
		"kind IN ('Deploy','Start','CompleteTask','EditVariables','RetryIncident')"},
	{"transitions", "chk_transitions_kind",
		"kind IN ('STARTED','STEP','INCIDENT_RAISED','COMPLETED')",
		"kind IN ('STARTED','STEP','INCIDENT_RAISED','COMPLETED','VARIABLES_EDITED','INCIDENT_RETRIED')"},
}

func repairMigration(tx *gorm.DB) error {
	if err := widenChecks(tx, repairChecks); err != nil {
		return err
	}
	return tx.Migrator().CreateIndex(&instanceCreationIndex{}, "instances_by_creation")
}

// widenChecks keeps tables, triggers, indexes and foreign keys in place.
// Only relaxing a CHECK is safe this way: existing rows already satisfy the
// narrower predicate, so no data needs to be revalidated.
func widenChecks(tx *gorm.DB, checks []widenedCheck) error {
	if tx.Dialector.Name() == "postgres" {
		for _, c := range checks {
			ddl := fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT %s, ADD CONSTRAINT %s CHECK (%s)", c.table, c.name, c.name, c.after)
			if err := tx.Exec(ddl).Error; err != nil {
				return err
			}
		}
		return nil
	}
	// SQLite cannot alter a constraint. Follow its documented procedure for
	// removing or relaxing CHECK constraints by editing the stored table SQL
	// inside the migration transaction.
	var version int64
	if err := tx.Raw("PRAGMA schema_version").Scan(&version).Error; err != nil {
		return err
	}
	if err := tx.Exec("PRAGMA writable_schema = ON").Error; err != nil {
		return err
	}
	for _, c := range checks {
		var ddl string
		if err := tx.Raw("SELECT sql FROM sqlite_schema WHERE type = 'table' AND name = ?", c.table).Scan(&ddl).Error; err != nil {
			return err
		}
		old := "CONSTRAINT `" + c.name + "` CHECK (" + c.before + ")"
		if strings.Count(ddl, old) != 1 {
			return fmt.Errorf("table %s does not have the expected constraint %s", c.table, c.name)
		}
		ddl = strings.Replace(ddl, old, "CONSTRAINT `"+c.name+"` CHECK ("+c.after+")", 1)
		q := tx.Exec("UPDATE sqlite_schema SET sql = ? WHERE type = 'table' AND name = ?", ddl, c.table)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return fmt.Errorf("table %s was not updated", c.table)
		}
	}
	if err := tx.Exec(fmt.Sprintf("PRAGMA schema_version = %d", version+1)).Error; err != nil {
		return err
	}
	if err := tx.Exec("PRAGMA writable_schema = OFF").Error; err != nil {
		return err
	}
	var result string
	if err := tx.Raw("PRAGMA integrity_check").Scan(&result).Error; err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("integrity check after widening constraints: %s", result)
	}
	return nil
}
