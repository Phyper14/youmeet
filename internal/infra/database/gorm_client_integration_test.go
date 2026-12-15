// gorm_client_integration_test.go
//go:build integration

package database

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"youmeet/internal/adapters/repositories"
	"youmeet/internal/core/domain/service"
	"youmeet/internal/testsupport"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type conflictFixture struct {
	ID    string `gorm:"primaryKey"`
	Label string
	Keep  string
}

// Provider reads transfer only the fields used by the service response.
func TestGormClient_ProviderServiceReadsProjectScalars(t *testing.T) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			dialect := sqlite.Open(filepath.Join(t.TempDir(), "provider.sqlite"))
			if engine == "postgres" {
				dialect = postgres.Open(testsupport.PostgresDSN(t))
			}
			db, err := openGORM(t.Context(), dialect)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			})
			if err := db.AutoMigrate(&service.Service{}); err != nil {
				t.Fatal(err)
			}

			repo := repositories.NewServiceRepository(&db)
			owned := service.Owned{
				ID: uuid.New(), ProfessionalID: uuid.New(), DurationMinutes: 30,
				Details: service.OwnedDetails{Name: "Original", Price: 10},
			}
			if err := repo.InsertOwned(t.Context(), owned); err != nil {
				t.Fatal(err)
			}

			var queries []string
			if err := db.db.Callback().Query().After("gorm:query").Register("test:provider_select", func(tx *gorm.DB) {
				queries = append(queries, tx.Statement.SQL.String())
			}); err != nil {
				t.Fatal(err)
			}
			wantColumns := []string{"id", "independent_professional_id", "name", "description", "price", "duration"}
			slices.Sort(wantColumns)
			assertProjection := func(t *testing.T) {
				t.Helper()
				if len(queries) != 1 {
					t.Fatalf("want one provider SELECT, got %v", queries)
				}
				selection, _, found := strings.Cut(queries[0], " FROM ")
				fields := strings.NewReplacer("\"", "", "`", "", " ", "").Replace(strings.TrimPrefix(selection, "SELECT "))
				selectedColumns := strings.Split(fields, ",")
				slices.Sort(selectedColumns)
				if !found || !slices.Equal(selectedColumns, wantColumns) {
					t.Errorf("want provider SELECT of %v, got %s", wantColumns, selection)
				}
			}
			t.Run("page", func(t *testing.T) {
				items, err := repo.ListOwned(t.Context(), owned.ProfessionalID, nil, 2)
				if err != nil || len(items) != 1 || items[0] != owned {
					t.Fatalf("list returned %+v, err = %v, want %+v", items, err, owned)
				}
				assertProjection(t)
			})
			t.Run("replacement_read_back", func(t *testing.T) {
				queries = nil
				owned.Details = service.OwnedDetails{Name: "Replacement"}
				updated, err := repo.ReplaceOwnedDetails(t.Context(), owned.ProfessionalID, owned.ID, owned.Details)
				if err != nil || updated != owned {
					t.Fatalf("replace returned %+v, err = %v, want %+v", updated, err, owned)
				}
				assertProjection(t)
			})
		})
	}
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
