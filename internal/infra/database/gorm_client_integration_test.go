// gorm_client_integration_test.go
//go:build integration

package database

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"youmeet/internal/adapters/repositories"
	"youmeet/internal/testsupport"
)

type conflictFixture struct {
	ID    string `gorm:"primaryKey"`
	Label string
	Keep  string
}

// TestGormClient_ConflictAndRollback proves both supported engines honor the
// conflict target and leave no effects when a transaction callback fails.
func TestGormClient_ConflictAndRollback(t *testing.T) {
	for _, tc := range []struct {
		name string
		open func(*testing.T) (repositories.DBClient, error)
	}{
		{"sqlite", func(t *testing.T) (repositories.DBClient, error) {
			t.Setenv("DB_TYPE", "sqlite")
			t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "conflict.sqlite"))
			return NewDBClient(t.Context())
		}},
		{"postgres", func(t *testing.T) (repositories.DBClient, error) {
			t.Setenv("DB_TYPE", "postgres")
			t.Setenv("DATABASE_URL", testsupport.PostgresDSN(t))
			return NewDBClient(t.Context())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := tc.open(t)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			})
			if err := db.AutoMigrate(&conflictFixture{}); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			client := db.WithContext(ctx)
			key := []string{"id"}
			original := conflictFixture{ID: "existing", Label: "first", Keep: "original"}
			n, err := client.InsertOnConflict(&original, key, nil)
			if err != nil || n != 1 {
				t.Fatalf("first insert affected %d, err = %v; want 1, nil", n, err)
			}

			conflict := conflictFixture{ID: "existing", Label: "changed", Keep: "ignored"}
			n, err = client.InsertOnConflict(&conflict, key, nil)
			if err != nil || n != 0 {
				t.Fatalf("ignored conflict affected %d, err = %v; want 0, nil", n, err)
			}
			var stored conflictFixture
			if err := client.First(&stored, "id = ?", original.ID); err != nil || stored != original {
				t.Fatalf("ignored conflict stored %+v, err = %v; want %+v", stored, err, original)
			}

			n, err = client.InsertOnConflict(&conflict, key, []string{"label"})
			if err != nil || n != 1 {
				t.Fatalf("updated conflict affected %d, err = %v; want 1, nil", n, err)
			}

			abort := errors.New("force rollback")
			err = db.Transaction(ctx, func(tx repositories.DBClient) error {
				n, err := tx.InsertOnConflict(&conflictFixture{ID: "new", Label: "rollback"}, key, nil)
				if n != 1 || err != nil {
					t.Errorf("transaction insert affected %d, err = %v; want 1, nil", n, err)
					return abort
				}
				n, err = tx.InsertOnConflict(&conflictFixture{ID: "existing", Label: "rollback"}, key, []string{"label"})
				if n != 1 || err != nil {
					t.Errorf("transaction update affected %d, err = %v; want 1, nil", n, err)
				}
				return abort
			})
			if !errors.Is(err, abort) {
				t.Fatalf("transaction error = %v; want %v", err, abort)
			}
			var records []conflictFixture
			if err := client.Find(&records); err != nil {
				t.Fatal(err)
			}
			want := conflictFixture{ID: "existing", Label: "changed", Keep: "original"}
			if len(records) != 1 || records[0] != want {
				t.Fatalf("stored rows after rollback = %+v; want only %+v", records, want)
			}
		})
	}
}
