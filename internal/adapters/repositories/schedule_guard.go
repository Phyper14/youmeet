// schedule_guard.go
package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"youmeet/internal/core/domain/appointment"
)

const initialScheduleRevision = "0"

type professionalScheduleGuard struct {
	ProfessionalID uuid.UUID `gorm:"primaryKey;type:uuid;not null"`
	Revision       string    `gorm:"type:text;not null"`
}

func (professionalScheduleGuard) TableName() string { return "professional_schedule_guards" }

// MigrateProfessionalScheduleGuardV1 adds the guard without touching existing schedule data.
func MigrateProfessionalScheduleGuardV1(db DBClient) error {
	if err := db.AutoMigrate(&professionalScheduleGuard{}); err != nil {
		return fmt.Errorf("migrate professional schedule guard v1: %w", err)
	}
	return nil
}

// WithProfessionalScheduleWrite serializes schedule-sensitive writes for a professional.
func WithProfessionalScheduleWrite(ctx context.Context, db DBClient, professionalID uuid.UUID, run func(DBClient) error) error {
	var opts *sql.TxOptions
	if db.DialectName() == "postgres" {
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	err := db.TransactionWithOptions(ctx, opts, func(tx DBClient) error {
		guard := professionalScheduleGuard{ProfessionalID: professionalID, Revision: initialScheduleRevision}
		// Updating the key to its current value locks an existing row and preserves its revision.
		count, err := tx.InsertOnConflict(&guard, []string{"professional_id"}, []string{"professional_id"})
		if err != nil {
			return fmt.Errorf("acquire professional schedule guard: %w", err)
		}
		if count != 1 {
			return fmt.Errorf("acquire professional schedule guard: expected one affected row, got %d", count)
		}
		return run(tx)
	})
	if err == nil {
		return nil
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return fmt.Errorf("professional schedule write: %w", context.Canceled)
	}
	var postgres *pgconn.PgError
	if errors.Is(ctx.Err(), context.DeadlineExceeded) ||
		errors.As(err, &postgres) && isTemporaryScheduleSQLState(postgres.Code) {
		return fmt.Errorf("%w: %w", appointment.ErrScheduleTemporarilyUnavailable, err)
	}
	return fmt.Errorf("professional schedule write: %w", err)
}

func isTemporaryScheduleSQLState(code string) bool {
	switch code {
	case "55P03", "40P01", "40001", "57014":
		return true
	default:
		return false
	}
}
