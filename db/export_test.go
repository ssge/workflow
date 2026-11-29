package db

import (
	"context"

	"gorm.io/gorm"
)

// MigrateThrough applies migrations up to version, simulating an older binary.
func MigrateThrough(ctx context.Context, database *gorm.DB, version int) error {
	all := migrations
	migrations = all[:version]
	defer func() { migrations = all }()
	return Migrate(ctx, database)
}
