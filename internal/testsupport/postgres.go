// postgres.go
//go:build integration

package testsupport

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// PostgresDSN isolates an integration test's connections in a temporary schema.
func PostgresDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("YOUMEET_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Fatal("YOUMEET_TEST_POSTGRES_DSN is required for PostgreSQL integration")
	}
	pool, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal("open PostgreSQL integration database")
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	})
	schema := "youmeet_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := pool.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		address, err := url.Parse(dsn)
		if err != nil {
			t.Fatal("parse PostgreSQL integration DSN")
		}
		query := address.Query()
		query.Set("search_path", schema)
		address.RawQuery = query.Encode()
		return address.String()
	}
	return dsn + " search_path=" + schema
}
