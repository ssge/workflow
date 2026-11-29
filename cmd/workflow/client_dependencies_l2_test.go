package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestL2ClientDependencies(t *testing.T) {
	root := filepath.Join("..", "..")
	t.Run("L2_Go_clients_have_no_DB_dependencies", func(t *testing.T) {
		cmd := exec.Command("go", "list", "-deps", "./internal/cli", "./internal/mcpserver", "./cmd/workflowctl", "./cmd/workflow-mcp")
		cmd.Dir = root
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("list client dependency graph: %v\n%s", err, output)
		}
		for _, pkg := range strings.Fields(string(output)) {
			if pkg == "database/sql" ||
				pkg == "github.com/ssge/workflow/db" || strings.HasPrefix(pkg, "github.com/ssge/workflow/db/") ||
				strings.HasPrefix(pkg, "gorm.io/") || strings.HasPrefix(pkg, "github.com/jinzhu/gorm") ||
				strings.HasPrefix(pkg, "github.com/jackc/pgx") || strings.HasPrefix(pkg, "github.com/lib/pq") ||
				strings.Contains(strings.ToLower(pkg), "sqlite") {
				t.Errorf("HTTP-only Go client depends on %s", pkg)
			}
		}
	})

	t.Run("L2_UI_has_no_DB_configuration_or_drivers", func(t *testing.T) {
		dbPattern := regexp.MustCompile(`(?i)WORKFLOW_(DATABASE|TEST_POSTGRES_DSN)|DATABASE_URL|\bdbname\s*=|SQLITE_DSN|POSTGRES_(DSN|USER|PASSWORD|HOST)|postgres(?:ql)?://|sqlite(?:3)?://|github\.com/(?:ssge/workflow/db|jackc/pgx)|gorm\.io/|better-sqlite3|node:sqlite|@electric-sql/pglite`)
		appSources := 0
		err := filepath.WalkDir(filepath.Join(root, "ui"), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				switch entry.Name() {
				case "e2e", "dist", "node_modules", "test-results", "playwright-report":
					return filepath.SkipDir
				}
				return nil
			}
			name := entry.Name()
			if name == "playwright.config.ts" || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			switch filepath.Ext(name) {
			case ".ts", ".tsx", ".js", ".jsx":
				appSources++
			case ".go", ".html", ".json", ".mjs", ".cjs":
			default:
				if !strings.HasPrefix(name, ".env") {
					return nil
				}
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if dbPattern.Match(data) {
				t.Errorf("HTTP-only UI file contains database configuration or a driver: %s", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if appSources == 0 {
			t.Fatal("no UI app source files to check for DB strings")
		}
	})
}
