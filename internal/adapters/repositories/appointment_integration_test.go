// appointment_integration_test.go
//go:build integration

package repositories_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"youmeet/internal/adapters/repositories"
	"youmeet/internal/core/domain/appointment"
	"youmeet/internal/infra/database"
	"youmeet/internal/testsupport"

	"github.com/google/uuid"
)

type failingClaimBatch struct {
	repositories.DBClient
}

func (db failingClaimBatch) TransactionWithOptions(ctx context.Context, opts *sql.TxOptions, run func(repositories.DBClient) error) error {
	return db.DBClient.TransactionWithOptions(ctx, opts, func(tx repositories.DBClient) error {
		return run(failingClaimBatch{tx})
	})
}

func (db failingClaimBatch) WithContext(ctx context.Context) repositories.DBClient {
	return failingClaimBatch{db.DBClient.WithContext(ctx)}
}

func (db failingClaimBatch) InsertOnConflict(value any, keys, updates []string) (int64, error) {
	count, err := db.DBClient.InsertOnConflict(value, keys, updates)
	if _, isClaims := value.(*[]appointment.Claim); err != nil || !isClaims {
		return count, err
	}
	// Force a real unique-key error after the appointment and claims are written.
	return count, db.Create(value)
}

// TestAppointmentRepository_RollsBackPartialClaims protects against stranded claims and partial bookings.
func TestAppointmentRepository_RollsBackPartialClaims(t *testing.T) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			db := openClaimTestDatabase(t, engine)
			repo := repositories.NewAppointmentRepository(db)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			professionalID := uuid.New()
			reserve := func(store appointment.BookingScheduleStore, appt *appointment.Appointment, buckets []int64) error {
				return store.WithBooking(ctx, professionalID, func(tx appointment.BookingScheduleTx) error {
					return tx.CreateAppointmentWithClaims(ctx, appt, buckets)
				})
			}
			start := time.Date(2026, time.December, 12, 9, 0, 0, 0, time.UTC)
			next := start.Add(15 * time.Minute)
			booking := func(from, to time.Time) *appointment.Appointment {
				return &appointment.Appointment{ID: uuid.New(), ClientID: uuid.New(), ProfessionalID: professionalID,
					ServiceID: uuid.New(), StartTime: from, EndTime: to, Status: "scheduled"}
			}
			existing := booking(next, next.Add(15*time.Minute))
			if err := reserve(repo, existing, []int64{next.Unix()}); err != nil {
				t.Fatalf("create existing appointment: %v", err)
			}
			assertOriginal := func(phase string) {
				t.Helper()
				var appointments []appointment.Appointment
				var claims []appointment.Claim
				if err := db.WithContext(ctx).Find(&appointments); err != nil {
					t.Fatal(err)
				}
				if err := db.WithContext(ctx).Find(&claims); err != nil {
					t.Fatal(err)
				}
				if len(appointments) != 1 || appointments[0].ID != existing.ID ||
					len(claims) != 1 || claims[0].AppointmentID != existing.ID || claims[0].BucketStartUnix != next.Unix() {
					t.Fatalf("%s: want only original appointment and occupied bucket; got appointments=%+v claims=%+v", phase, appointments, claims)
				}
			}

			overlapping := booking(start, existing.EndTime)
			err := reserve(repo, overlapping, []int64{start.Unix(), next.Unix()})
			if !errors.Is(err, appointment.ErrSlotUnavailable) {
				t.Fatalf("partial conflict error = %v; want slot unavailable", err)
			}
			assertOriginal("partial conflict")

			free := booking(start, next)
			failingRepo := repositories.NewAppointmentRepository(failingClaimBatch{db})
			err = reserve(failingRepo, free, []int64{start.Unix()})
			if err == nil || errors.Is(err, appointment.ErrSlotUnavailable) {
				t.Fatalf("injected unique violation error = %v; want storage failure", err)
			}
			assertOriginal("injected unique violation")

			if err := reserve(repo, free, []int64{start.Unix()}); err != nil {
				t.Fatalf("book previously free bucket after rollback: %v", err)
			}
			var claim appointment.Claim
			err = db.WithContext(ctx).First(&claim, "professional_id = ? AND bucket_start_unix = ?", professionalID, start.Unix())
			if err != nil || claim.AppointmentID != free.ID {
				t.Fatalf("reclaimed bucket: got appointment %v, err %v; want %v", claim.AppointmentID, err, free.ID)
			}
		})
	}
}

func openClaimTestDatabase(t *testing.T, engine string) repositories.DBClient {
	t.Helper()
	var db repositories.DBClient
	var err error
	if engine == "sqlite" {
		db, err = database.NewSQLiteClient(t.Context(), filepath.Join(t.TempDir(), "claims.sqlite"))
	} else {
		db, err = database.NewPostgresClient(t.Context(), testsupport.PostgresDSN(t))
	}
	if err != nil {
		t.Fatal("open booking integration database")
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := db.AutoMigrate(&appointment.Appointment{}, &appointment.Claim{}); err != nil {
		t.Fatal(err)
	}
	if err := repositories.MigrateProfessionalScheduleGuardV1(db); err != nil {
		t.Fatal(err)
	}
	return db
}
