// weekly_availability_integration_test.go
//go:build integration

package repositories_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/mattn/go-sqlite3"

	"youmeet/internal/adapters/repositories"
	"youmeet/internal/core/domain/appointment"
	"youmeet/internal/core/domain/user"
	"youmeet/internal/core/services"
	"youmeet/internal/infra/database"
	"youmeet/internal/testsupport"
)

type availabilityFixture struct {
	first, second             repositories.DBClient
	accountID, professionalID uuid.UUID
	reservation               appointment.Appointment
	claim                     appointment.Claim
}

func openAvailabilityFixture(t *testing.T, engine string) availabilityFixture {
	t.Helper()
	open, address := database.NewSQLiteClient, filepath.Join(t.TempDir(), "weekly.db")+"?_journal_mode=WAL"
	if engine == "postgres" {
		open, address = database.NewPostgresClient, testsupport.PostgresDSN(t)
	}
	connect := func() repositories.DBClient {
		t.Helper()
		db, err := open(t.Context(), address)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		return db
	}
	f := availabilityFixture{first: connect(), second: connect(), accountID: uuid.New(), professionalID: uuid.New()}
	if err := f.first.AutoMigrate(&user.User{}, &user.Professional{}, &appointment.Availability{}, &appointment.Appointment{}, &appointment.Claim{}); err != nil {
		t.Fatal(err)
	}
	if err := repositories.MigrateProfessionalScheduleGuardV1(f.first); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	f.reservation = appointment.Appointment{ID: uuid.New(), ClientID: uuid.New(), ProfessionalID: f.professionalID,
		ServiceID: uuid.New(), StartTime: start, EndTime: start.Add(15 * time.Minute), Status: "scheduled", CreatedAt: start}
	f.claim = appointment.Claim{ProfessionalID: f.professionalID, AppointmentID: f.reservation.ID, BucketStartUnix: start.Unix()}
	for _, row := range []any{
		&user.User{ID: f.accountID, Email: f.accountID.String() + "@example.test", Name: "Professional", Role: "professional"},
		&user.Professional{ID: f.professionalID, UserID: f.accountID},
		&appointment.Availability{ID: uuid.New(), ProfessionalID: f.professionalID, DayOfWeek: "monday", StartTime: "09:00", EndTime: "10:00"},
		&f.reservation,
		&f.claim,
	} {
		if err := f.first.Create(row); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.first.First(&f.reservation, "id = ?", f.reservation.ID); err != nil {
		t.Fatal(err)
	}
	return f
}

type availabilityTxHook struct {
	repositories.DBClient
	first                func(context.Context) error
	deleteErr, insertErr error
	context              context.Context
	attempts             *int
}

func (db availabilityTxHook) TransactionWithOptions(ctx context.Context, opts *sql.TxOptions, run func(repositories.DBClient) error) error {
	if db.attempts != nil {
		*db.attempts++
	}
	return db.DBClient.TransactionWithOptions(ctx, opts, func(tx repositories.DBClient) error {
		db.DBClient, db.context = tx, ctx
		return run(db)
	})
}

func (db availabilityTxHook) First(dest any, conds ...any) error {
	err := db.DBClient.First(dest, conds...)
	if db.first != nil {
		if hookErr := db.first(db.context); hookErr != nil {
			return hookErr
		}
	}
	return err
}

func (db availabilityTxHook) Delete(value any, conds ...any) error {
	if err := db.DBClient.Delete(value, conds...); err != nil {
		return err
	}
	return db.deleteErr
}

func (db availabilityTxHook) Create(value any) error {
	if err := db.DBClient.Create(value); err != nil {
		return err
	}
	return db.insertErr
}

func waitAvailabilitySignal(ctx context.Context, signal <-chan struct{}) error {
	select {
	case <-signal:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func readAvailabilityResult[T any](t *testing.T, ctx context.Context, result <-chan T) T {
	t.Helper()
	select {
	case value := <-result:
		return value
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		var zero T
		return zero
	}
}

// Conditional edits protect against lost updates while readers observe a coherent week.
func TestWeeklyAvailability_ConditionalReplacement(t *testing.T) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			f := openAvailabilityFixture(t, engine)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			provider := services.NewProviderService(repositories.NewProfessionalRepository(f.first), nil)
			owner, err := provider.ResolveOwner(ctx, f.accountID)
			if err != nil {
				t.Fatal(err)
			}
			first := services.NewWeeklyAvailabilityService(repositories.NewAvailabilityRepository(f.first))
			second := services.NewWeeklyAvailabilityService(repositories.NewAvailabilityRepository(f.second))
			old, err := first.ReadWeekly(ctx, owner)
			legacy := []appointment.WeeklyWindow{{DayOfWeek: "monday", StartTime: "09:00", EndTime: "10:00"}}
			if err != nil || old.Revision != "0" || !reflect.DeepEqual(old.Windows, legacy) {
				t.Fatalf("expected legacy week at initial revision, got %+v and %v", old, err)
			}

			t.Run("owner_mismatch", func(t *testing.T) {
				foreignAccount, foreignProfile := uuid.New(), uuid.New()
				for _, row := range []any{
					&user.User{ID: foreignAccount, Email: foreignAccount.String() + "@example.test", Name: "Foreign professional", Role: "professional"},
					&user.Professional{ID: foreignProfile, UserID: foreignAccount},
				} {
					if err := f.first.Create(row); err != nil {
						t.Fatal(err)
					}
				}
				writer := repositories.NewAvailabilityRepository(f.first)
				reader := repositories.NewAvailabilityRepository(f.second)
				foreignWindows := []appointment.WeeklyWindow{{DayOfWeek: "tuesday", StartTime: "13:00", EndTime: "14:00"}}
				_, err := writer.ReplaceWeekly(ctx, foreignAccount, foreignProfile, "0", uuid.NewString(), foreignWindows)
				if err != nil {
					t.Fatalf("seed foreign week: %v", err)
				}
				foreignWeek, err := reader.ReadWeekly(ctx, foreignProfile)
				if err != nil || !reflect.DeepEqual(foreignWeek.Windows, foreignWindows) {
					t.Fatalf("read seeded foreign week: got %+v and %v", foreignWeek, err)
				}

				// A valid current revision cannot authorize a different professional's account.
				_, err = writer.ReplaceWeekly(ctx, foreignAccount, f.professionalID, old.Revision, uuid.NewString(), foreignWindows)
				if !errors.Is(err, user.ErrIndependentProfileRequired) {
					t.Errorf("mismatched account and profile: got %v, want independent professional rejection", err)
				}
				ownerAfter, err := reader.ReadWeekly(ctx, f.professionalID)
				if err != nil || !reflect.DeepEqual(ownerAfter, old) {
					t.Errorf("target week changed: got %+v and %v, want %+v", ownerAfter, err, old)
				}
				foreignAfter, err := reader.ReadWeekly(ctx, foreignProfile)
				if err != nil || !reflect.DeepEqual(foreignAfter, foreignWeek) {
					t.Errorf("caller week changed: got %+v and %v, want %+v", foreignAfter, err, foreignWeek)
				}
			})

			revisionRead, finishRead := make(chan struct{}), make(chan struct{}, 1)
			defer close(finishRead)
			snapshot := services.NewWeeklyAvailabilityService(repositories.NewAvailabilityRepository(availabilityTxHook{
				DBClient: f.first,
				first: func(ctx context.Context) error {
					close(revisionRead)
					return waitAvailabilitySignal(ctx, finishRead)
				},
			}))
			type result struct {
				week appointment.WeeklySchedule
				err  error
			}
			read := make(chan result, 1)
			go func() {
				week, err := snapshot.ReadWeekly(ctx, owner)
				read <- result{week, err}
			}()
			if err := waitAvailabilitySignal(ctx, revisionRead); err != nil {
				t.Fatal(err)
			}
			newWindow := appointment.WeeklyWindow{DayOfWeek: "monday", StartTime: "11:00", EndTime: "12:00"}
			updated, err := second.ReplaceWeekly(ctx, f.accountID, owner, old.Revision, []appointment.WeeklyWindow{newWindow})
			if err != nil || updated.Revision == old.Revision {
				t.Fatalf("expected replacement while the earlier read was open, got %+v and %v", updated, err)
			}
			// Returning from the hook lets the existing snapshot read its hours.
			finishRead <- struct{}{}
			snapshotResult := readAvailabilityResult(t, ctx, read)
			if snapshotResult.err != nil || !reflect.DeepEqual(snapshotResult.week, old) {
				t.Fatalf("expected old revision and hours in one snapshot, got %+v", snapshotResult)
			}

			start := make(chan struct{})
			results := make(chan result, 2)
			adjacent := []appointment.WeeklyWindow{
				{DayOfWeek: "sunday", StartTime: "23:15", EndTime: "24:00"},
				{DayOfWeek: "sunday", StartTime: "23:00", EndTime: "23:15"},
			}
			for _, editor := range []*services.WeeklyAvailabilityService{first, second} {
				go func() {
					if err := waitAvailabilitySignal(ctx, start); err != nil {
						results <- result{err: err}
						return
					}
					week, err := editor.ReplaceWeekly(ctx, f.accountID, owner, updated.Revision, adjacent)
					results <- result{week, err}
				}()
			}
			close(start)
			winner, loser := readAvailabilityResult(t, ctx, results), readAvailabilityResult(t, ctx, results)
			if winner.err != nil {
				winner, loser = loser, winner
			}
			want := []appointment.WeeklyWindow{adjacent[1], adjacent[0]}
			if winner.err != nil || !errors.Is(loser.err, appointment.ErrScheduleRevisionConflict) ||
				winner.week.Revision == updated.Revision || !reflect.DeepEqual(winner.week.Windows, want) {
				t.Fatalf("expected one canonical replacement and one stale conflict, got %+v and %+v", winner, loser)
			}
			current, err := second.ReadWeekly(ctx, owner)
			if err != nil || !reflect.DeepEqual(current, winner.week) {
				t.Fatalf("expected persisted winner, got %+v and %v", current, err)
			}
			cleared, err := first.ReplaceWeekly(ctx, f.accountID, owner, current.Revision, []appointment.WeeklyWindow{})
			if err != nil || cleared.Revision == current.Revision || cleared.Windows == nil || len(cleared.Windows) != 0 {
				t.Fatalf("expected an empty replacement and new revision, got %+v and %v", cleared, err)
			}
			persisted, err := second.ReadWeekly(ctx, owner)
			if err != nil || !reflect.DeepEqual(persisted, cleared) {
				t.Fatalf("expected persisted empty schedule, got %+v and %v", persisted, err)
			}
			var bookings []appointment.Appointment
			var claims []appointment.Claim
			if err := f.second.Find(&bookings); err != nil {
				t.Fatal(err)
			}
			if err := f.second.Find(&claims); err != nil {
				t.Fatal(err)
			}
			if len(bookings) != 1 || bookings[0] != f.reservation || len(claims) != 1 || claims[0] != f.claim {
				t.Fatalf("expected original booking and claim, got %+v and %+v", bookings, claims)
			}
		})
	}
}

// A failed edit leaves its original hours and revision committed and is never replayed.
func TestWeeklyAvailability_RollsBackAndTimesOut(t *testing.T) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			f := openAvailabilityFixture(t, engine)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			reader := repositories.NewAvailabilityRepository(f.second)
			original, err := reader.ReadWeekly(ctx, f.professionalID)
			if err != nil {
				t.Fatal(err)
			}
			assertOriginal := func(t *testing.T) {
				t.Helper()
				got, err := reader.ReadWeekly(ctx, f.professionalID)
				if err != nil || !reflect.DeepEqual(got, original) {
					t.Fatalf("expected original week and revision, got %+v and %v", got, err)
				}
			}
			windows := []appointment.WeeklyWindow{{DayOfWeek: "tuesday", StartTime: "10:00", EndTime: "11:00"}}
			revision, injected := uuid.NewString(), errors.New("injected availability write error")
			for _, tc := range []struct {
				name                 string
				deleteErr, insertErr error
			}{
				{name: "after_delete", deleteErr: injected},
				{name: "after_insert", insertErr: injected},
			} {
				t.Run(tc.name, func(t *testing.T) {
					attempts := 0
					writer := repositories.NewAvailabilityRepository(availabilityTxHook{
						DBClient: f.first, attempts: &attempts, deleteErr: tc.deleteErr, insertErr: tc.insertErr,
					})
					_, err := writer.ReplaceWeekly(ctx, f.accountID, f.professionalID, original.Revision, revision, windows)
					if !errors.Is(err, injected) || attempts != 1 {
						t.Fatalf("expected one attempt and the injected error, got %d and %v", attempts, err)
					}
					assertOriginal(t)
				})
			}

			held, release := make(chan struct{}), make(chan struct{}, 1)
			defer close(release)
			holder := make(chan error, 1)
			go func() {
				holder <- repositories.WithProfessionalScheduleWrite(ctx, f.first, f.professionalID, func(repositories.DBClient) error {
					close(held)
					return waitAvailabilitySignal(ctx, release)
				})
			}()
			select {
			case <-held:
			case err := <-holder:
				t.Fatalf("failed to hold guard: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			deadline, stop := context.WithTimeout(ctx, time.Second)
			defer stop()
			attempts := 0
			contender := repositories.NewAvailabilityRepository(availabilityTxHook{DBClient: f.second, attempts: &attempts})
			_, err = contender.ReplaceWeekly(deadline, f.accountID, f.professionalID, original.Revision, revision, windows)
			if attempts != 1 {
				t.Fatalf("expected one lock attempt, got %d", attempts)
			}
			if engine == "postgres" {
				if !errors.Is(err, appointment.ErrScheduleTemporarilyUnavailable) {
					t.Fatalf("expected PostgreSQL temporary schedule error, got %v", err)
				}
			} else {
				var busy sqlite3.Error
				if !errors.As(err, &busy) || busy.Code != sqlite3.ErrBusy && busy.Code != sqlite3.ErrLocked {
					t.Fatalf("expected SQLite busy or locked, got %v", err)
				}
			}
			release <- struct{}{}
			if err := readAvailabilityResult(t, ctx, holder); err != nil {
				t.Fatal(err)
			}
			assertOriginal(t)
			got, err := contender.ReplaceWeekly(ctx, f.accountID, f.professionalID, original.Revision, revision, windows)
			if err != nil || got.Revision != revision || !reflect.DeepEqual(got.Windows, windows) || attempts != 2 {
				t.Fatalf("expected successful explicit retry, got %+v, %v and %d attempts", got, err, attempts)
			}
		})
	}
}
