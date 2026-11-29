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

func TestCorrelationMigrationUpgradesPopulatedStore(t *testing.T) {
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
			must(t, db.MigrateThrough(ctx, database, 5))
			exec := func(sql string) error { return database.Exec(sql).Error }
			must(t, exec(`INSERT INTO definitions VALUES ('p',1,'r1','[]','{}',0)`))
			must(t, exec(`INSERT INTO instances(instance_id,process_key,version,variables,created_at) VALUES ('a','p',1,'{}',0), ('b','p',1,'{}',0)`))
			must(t, exec(`INSERT INTO activations VALUES ('wa','a','ta','catch','WAITING'), ('wb','b','tb','catch','WAITING')`))
			must(t, exec(`INSERT INTO operations(operation_id,idempotency_key,kind,target,payload)
				VALUES ('edit','edit','EditVariables','{"instanceId":"a"}','{}')`))
			correlate := `INSERT INTO operations(operation_id,idempotency_key,kind,target,payload)
				VALUES ('message','message','Correlate','{}','{}')`
			if exec(correlate) == nil {
				t.Fatal("version 5 accepted the Correlate command kind")
			}

			must(t, db.Migrate(ctx, database))
			must(t, exec(correlate))
			if exec(`INSERT INTO operations(operation_id,idempotency_key,kind,target,payload)
				VALUES ('unknown','unknown','Unknown','{}','{}')`) == nil {
				t.Fatal("widened command kinds accepted an unknown kind")
			}
			if exec(`UPDATE operations SET kind = 'Start' WHERE operation_id = 'edit'`) == nil {
				t.Fatal("upgrade dropped the immutable request guard")
			}
			subscribe := func(activation, instance string) error {
				return exec(`INSERT INTO message_subscriptions(activation_id,instance_id,element_id,message_name,correlation_key,created_at)
					VALUES ('` + activation + `','` + instance + `','catch','Order delivered','order-42',0)`)
			}
			must(t, subscribe("wa", "a"))
			if subscribe("wb", "b") == nil {
				t.Fatal("two ACTIVE subscriptions share a message name and key")
			}
			must(t, exec(`UPDATE message_subscriptions SET state = 'CONSUMED' WHERE activation_id = 'wa'`))
			must(t, subscribe("wb", "b"))
		})
	}
}
