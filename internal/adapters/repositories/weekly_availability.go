// weekly_availability.go
package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"youmeet/internal/core/domain/appointment"
	"youmeet/internal/core/domain/user"
)

func (r *AvailabilityRepository) ReadWeekly(ctx context.Context, professionalID uuid.UUID) (appointment.WeeklySchedule, error) {
	var week appointment.WeeklySchedule
	var opts *sql.TxOptions
	if r.db.DialectName() == "postgres" {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	err := r.db.TransactionWithOptions(ctx, opts, func(tx DBClient) error {
		revision, err := readScheduleRevision(tx, professionalID)
		if err != nil {
			return err
		}
		var rows []appointment.Availability
		if err := tx.Where("professional_id = ?", professionalID).FindIDPage(&rows, appointment.MaxWeeklyWindows+1); err != nil {
			return fmt.Errorf("read stored weekly windows: %w", err)
		}
		windows := make([]appointment.WeeklyWindow, 0, len(rows))
		for _, row := range rows {
			windows = append(windows, appointment.WeeklyWindow{DayOfWeek: row.DayOfWeek, StartTime: row.StartTime, EndTime: row.EndTime})
		}
		week = appointment.WeeklySchedule{Revision: revision, Windows: windows}
		return nil
	})
	if err != nil {
		return appointment.WeeklySchedule{}, fmt.Errorf("read weekly schedule snapshot: %w", err)
	}
	return week, nil
}

func (r *AvailabilityRepository) ReplaceWeekly(ctx context.Context, accountID, professionalID uuid.UUID, expected, nextRevision string, windows []appointment.WeeklyWindow) (appointment.WeeklySchedule, error) {
	rows := make([]appointment.Availability, 0, len(windows))
	for _, window := range windows {
		id, err := uuid.NewRandom()
		if err != nil {
			return appointment.WeeklySchedule{}, fmt.Errorf("generate weekly window ID: %w", err)
		}
		rows = append(rows, appointment.Availability{ID: id, ProfessionalID: professionalID,
			DayOfWeek: window.DayOfWeek, StartTime: window.StartTime, EndTime: window.EndTime})
	}
	err := WithProfessionalScheduleWrite(ctx, r.db, professionalID, func(tx DBClient) error {
		profile, err := NewProfessionalRepository(tx).FindIndependentByUserID(ctx, accountID)
		if err != nil {
			return err
		}
		if profile == uuid.Nil || profile != professionalID {
			return user.ErrIndependentProfileRequired
		}
		revision, err := readScheduleRevision(tx, professionalID)
		if err != nil {
			return err
		}
		if revision != expected {
			return appointment.ErrScheduleRevisionConflict
		}
		if err := tx.Delete(&appointment.Availability{}, "professional_id = ?", professionalID); err != nil {
			return fmt.Errorf("delete owned weekly windows: %w", err)
		}
		if len(rows) != 0 {
			if err := tx.Create(&rows); err != nil {
				return fmt.Errorf("insert replacement weekly windows: %w", err)
			}
		}
		count, err := tx.Where("professional_id = ?", professionalID).
			UpdateFields(&professionalScheduleGuard{}, map[string]any{"revision": nextRevision})
		if err != nil {
			return fmt.Errorf("publish weekly schedule revision: %w", err)
		}
		if count != 1 {
			return fmt.Errorf("publish weekly schedule revision: expected one affected row, got %d", count)
		}
		return nil
	})
	if err != nil {
		return appointment.WeeklySchedule{}, fmt.Errorf("replace weekly schedule transaction: %w", err)
	}
	return appointment.WeeklySchedule{Revision: nextRevision, Windows: append(make([]appointment.WeeklyWindow, 0, len(windows)), windows...)}, nil
}

func readScheduleRevision(db DBClient, professionalID uuid.UUID) (string, error) {
	var guard professionalScheduleGuard
	if err := db.First(&guard, "professional_id = ?", professionalID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return initialScheduleRevision, nil
		}
		return "", fmt.Errorf("read professional schedule revision: %w", err)
	}
	return guard.Revision, nil
}
