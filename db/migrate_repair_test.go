package db_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ssge/workflow/db"
	"github.com/ssge/workflow/internal/testdb"
)

func TestRepairMigrationUpgradesPopulatedStore(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			dsn := os.Getenv("WORKFLOW_TEST_POSTGRES_DSN")
			if driver == "postgres" && dsn == "" {
				t.Skip("set WORKFLOW_TEST_POSTGRES_DSN to run PostgreSQL contracts")
			}
			connection := filepath.Join(t.TempDir(), "upgrade.db")
			if driver == "postgres" {
				connection = testdb.PostgresSchema(t, dsn)
			}
			database, err := db.Open(driver, connection)
			must(t, err)
			pool, err := database.DB()
			must(t, err)
			t.Cleanup(func() { pool.Close() })
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			must(t, db.MigrateThrough(ctx, database, 4))
			exec := func(sql string) error { return database.Exec(sql).Error }
			must(t, exec(`INSERT INTO definitions VALUES ('p',1,'r1','[]','{}',0)`))
			must(t, exec(`INSERT INTO instances(instance_id,process_key,version,variables,created_at) VALUES ('a','p',1,'{}',0)`))
			must(t, exec(`INSERT INTO transitions VALUES ('a',1,'STARTED',NULL,0)`))
			if exec(`INSERT INTO transitions VALUES ('a',2,'VARIABLES_EDITED',NULL,0)`) == nil {
				t.Fatal("version 4 accepted a repair journal kind")
			}

			must(t, db.Migrate(ctx, database))
			must(t, exec(`INSERT INTO operations(operation_id,idempotency_key,kind,target,payload)
				VALUES ('edit','edit','EditVariables','{"instanceId":"a"}','{}')`))
			must(t, exec(`INSERT INTO transitions VALUES ('a',2,'VARIABLES_EDITED',NULL,0), ('a',3,'INCIDENT_RETRIED','x',0)`))
			if exec(`INSERT INTO transitions VALUES ('a',4,'UNKNOWN',NULL,0)`) == nil {
				t.Fatal("widened journal kinds accepted an unknown kind")
			}
			if exec(`UPDATE transitions SET at_ms = 1 WHERE instance_id = 'a'`) == nil {
				t.Fatal("upgrade dropped the immutable journal guard")
			}
			var count int64
			must(t, database.Table("transitions").Where("instance_id = ?", "a").Count(&count).Error)
			if count != 3 {
				t.Fatalf("journal rows after upgrade = %d, want 3", count)
			}
			if !database.Migrator().HasIndex("instances", "instances_by_creation") {
				t.Fatal("instance listing index is missing")
			}
		})
	}
}
