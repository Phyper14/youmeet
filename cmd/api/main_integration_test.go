// main_integration_test.go
//go:build integration

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/mattn/go-sqlite3"

	"youmeet/internal/adapters/handlers/appointment_handler"
	"youmeet/internal/adapters/handlers/provider_handler"
	"youmeet/internal/adapters/repositories"
	"youmeet/internal/core/domain/appointment"
	"youmeet/internal/core/domain/service"
	"youmeet/internal/core/domain/user"
	"youmeet/internal/infra/database"
	"youmeet/internal/testsupport"
)

func bookingIntegrationPools(t *testing.T, engine string) (repositories.DBClient, repositories.DBClient) {
	t.Helper()
	first, second := openBookingIntegrationPools(t, engine)
	if err := migrate(first); err != nil {
		t.Fatal(err)
	}
	return first, second
}

func openBookingIntegrationPools(t *testing.T, engine string) (repositories.DBClient, repositories.DBClient) {
	t.Helper()
	open, address := database.NewSQLiteClient, filepath.Join(t.TempDir(), "booking.db")
	if engine == "postgres" {
		open, address = database.NewPostgresClient, testsupport.PostgresDSN(t)
	}
	connect := func() repositories.DBClient {
		db, err := open(t.Context(), address)
		if err != nil {
			t.Fatal("open booking integration database", engine)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		return db
	}
	return connect(), connect()
}

// Additive startup preserves booking data while independent pools contend for the same guard.
func TestScheduleGuard_UpgradesAndSerializes(t *testing.T) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			first, second := openBookingIntegrationPools(t, engine)
			if err := first.AutoMigrate(&appointment.Availability{}, &appointment.Appointment{}, &appointment.Claim{}); err != nil {
				t.Fatal(err)
			}
			professionalID := uuid.New()
			start := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
			legacy := appointment.Appointment{ID: uuid.New(), ProfessionalID: professionalID, ClientID: uuid.New(), ServiceID: uuid.New(),
				StartTime: start, EndTime: start.Add(15 * time.Minute), Status: "scheduled"}
			claimed := legacy
			claimed.ID, claimed.StartTime, claimed.EndTime = uuid.New(), legacy.EndTime, legacy.EndTime.Add(15*time.Minute)
			hour := appointment.Availability{ID: uuid.New(), ProfessionalID: professionalID, DayOfWeek: "monday", StartTime: "09:00", EndTime: "10:00"}
			claim := appointment.Claim{ProfessionalID: professionalID, BucketStartUnix: claimed.StartTime.Unix(), AppointmentID: claimed.ID}
			for _, row := range []any{&hour, &legacy, &claimed, &claim} {
				if err := first.Create(row); err != nil {
					t.Fatal(err)
				}
			}

			type scheduleRows struct {
				hours        []appointment.Availability
				appointments []appointment.Appointment
				claims       []appointment.Claim
			}
			readRows := func() scheduleRows {
				t.Helper()
				var result scheduleRows
				if err := first.FindIDPage(&result.hours, 10); err != nil {
					t.Fatal(err)
				}
				if err := first.FindIDPage(&result.appointments, 10); err != nil {
					t.Fatal(err)
				}
				if err := first.Find(&result.claims); err != nil {
					t.Fatal(err)
				}
				return result
			}
			before := readRows()
			for range 2 {
				if err := migrate(first); err != nil {
					t.Fatal(err)
				}
			}
			if got := readRows(); !reflect.DeepEqual(got, before) {
				t.Fatalf("upgrade changed existing schedule, appointments or claims: got %+v, want %+v", got, before)
			}

			for _, phase := range []string{"first_use", "existing_guard"} {
				t.Run(phase, func(t *testing.T) {
					checkGuardContention(t, engine, first, second, professionalID)
				})
			}
		})
	}
}

func checkGuardContention(t *testing.T, engine string, first, second repositories.DBClient, professionalID uuid.UUID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	held := make(chan struct{})
	release := make(chan struct{}, 1)
	defer close(release)
	holderResult := make(chan error, 1)
	go func() {
		holderResult <- repositories.WithProfessionalScheduleWrite(ctx, first, professionalID, func(repositories.DBClient) error {
			close(held)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-held:
	case err := <-holderResult:
		t.Fatalf("first writer failed to acquire guard: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	noop := func(repositories.DBClient) error { return nil }
	if engine == "postgres" {
		if err := repositories.WithProfessionalScheduleWrite(ctx, second, uuid.New(), noop); err != nil {
			t.Fatalf("different professional should proceed while first guard is held: %v", err)
		}
	}
	contenderCtx, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	entered := false
	err := repositories.WithProfessionalScheduleWrite(contenderCtx, second, professionalID, func(repositories.DBClient) error {
		entered = true
		return nil
	})
	if entered {
		t.Fatal("second writer entered before the first released the guard")
	}
	if engine == "sqlite" {
		var busy sqlite3.Error
		if !errors.As(err, &busy) || (busy.Code != sqlite3.ErrBusy && busy.Code != sqlite3.ErrLocked) {
			t.Fatalf("expected SQLite busy or locked, got %v", err)
		}
	} else if !errors.Is(err, appointment.ErrScheduleTemporarilyUnavailable) {
		t.Fatalf("expected PostgreSQL temporary schedule error, got %v", err)
	}
	release <- struct{}{}
	if err := <-holderResult; err != nil {
		t.Fatalf("first writer failed to commit: %v", err)
	}
	if err := repositories.WithProfessionalScheduleWrite(ctx, second, professionalID, noop); err != nil {
		t.Fatalf("next writer failed after guard release: %v", err)
	}
}

type simultaneousBookingWrite struct {
	repositories.DBClient
	beforeWrite func(context.Context) error
}

func (db simultaneousBookingWrite) TransactionWithOptions(ctx context.Context, opts *sql.TxOptions, run func(repositories.DBClient) error) error {
	if err := db.beforeWrite(ctx); err != nil {
		return err
	}
	return db.DBClient.TransactionWithOptions(ctx, opts, run)
}

// Competing customers and services share the professional's occupied buckets across database pools.
func TestRouter_PreventsOverlappingBookings(t *testing.T) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			firstDB, secondDB := bookingIntegrationPools(t, engine)
			var reached atomic.Int32
			both := make(chan struct{})
			beforeWrite := func(ctx context.Context) error {
				switch reached.Add(1) {
				case 2:
					close(both)
				}
				select {
				case <-both:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			first := customerTestRouter(firstDB, firstDB, simultaneousBookingWrite{firstDB, beforeWrite}, bookingClock)
			second := customerTestRouter(secondDB, secondDB, simultaneousBookingWrite{secondDB, beforeWrite}, bookingClock)
			clientA := createCustomerFixture(t, firstDB, "first@example.test", "client")
			clientB := createCustomerFixture(t, firstDB, "second@example.test", "client")
			tokenA := loginCustomerFixture(t, first, "first@example.test")
			tokenB := loginCustomerFixture(t, second, "second@example.test")
			pro, svcA := createAvailabilityOffering(t, firstDB, nil, 30)
			svcB := uuid.New()
			if err := firstDB.Create(&service.Service{ID: svcB, Name: "Second offering", Duration: 30, IndependentProfessionalID: &pro}); err != nil {
				t.Fatal(err)
			}
			bookingHours(t, firstDB, pro, "09:00", "11:00")
			bodyA := bookingBody(pro, svcA, "2026-12-07T09:00:00Z")
			bodyB := bookingBody(pro, svcB, "2026-12-07T09:15:00Z")
			responseA, responseB := make(chan *httptest.ResponseRecorder, 1), make(chan *httptest.ResponseRecorder, 1)
			go func() { responseA <- sendBooking(first, tokenA, bodyA) }()
			go func() { responseB <- sendBooking(second, tokenB, bodyB) }()
			a, b := <-responseA, <-responseB
			if reached.Load() != 2 || min(a.Code, b.Code) != 201 || max(a.Code, b.Code) != 409 {
				t.Fatalf("expected one 201 and one 409 after both reached first write, got %d %s and %d %s", a.Code, a.Body, b.Code, b.Body)
			}
			winner, loser, winnerID, retryToken, retryBody := a, b, clientA, tokenA, bodyA
			if b.Code == 201 {
				winner, loser, winnerID, retryToken, retryBody = b, a, clientB, tokenB, bodyB
			}
			requireCustomerError(t, loser, 409, "slot_unavailable", "")
			var booked appointment.Appointment
			if err := json.Unmarshal(winner.Body.Bytes(), &booked); err != nil || booked.ClientID != winnerID {
				t.Fatalf("wrong customer on winning booking: %v", err)
			}
			bookingRows(t, firstDB, 1, 2)
			var saved appointment.Appointment
			if err := firstDB.First(&saved, "id = ?", booked.ID); err != nil || saved.ClientID != winnerID {
				t.Fatalf("winner was not persisted: %v", err)
			}
			var claims []appointment.Claim
			if err := firstDB.Find(&claims, "appointment_id = ?", booked.ID); err != nil || len(claims) != 2 {
				t.Fatalf("expected two claims for the winning appointment, got %d: %v", len(claims), err)
			}
			requireCustomerError(t, sendBooking(first, retryToken, retryBody), 409, "slot_unavailable", "")
			if r := sendBooking(first, tokenA, bookingBody(pro, svcA, booked.EndTime.Format(time.RFC3339))); r.Code != 201 {
				t.Fatalf("expected half-open boundary to allow adjacent appointment, got %d %s", r.Code, r.Body)
			}
			otherPro, otherSvc := createAvailabilityOffering(t, firstDB, nil, 30)
			bookingHours(t, firstDB, otherPro, "09:00", "11:00")
			if r := sendBooking(first, tokenA, bookingBody(otherPro, otherSvc, booked.StartTime.Format(time.RFC3339))); r.Code != 201 {
				t.Fatalf("expected another professional to be bookable at the same time, got %d %s", r.Code, r.Body)
			}
			bookingRows(t, firstDB, 3, 6)
		})
	}
}

// Bookings recorded before claims were introduced still block overlapping starts.
func TestRouter_RejectsLegacyAppointmentOverlap(t *testing.T) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			db, _ := bookingIntegrationPools(t, engine)
			router := customerTestRouter(db, db, db, bookingClock)
			createCustomerFixture(t, db, "new@example.test", "client")
			token := loginCustomerFixture(t, router, "new@example.test")
			pro, svc := createAvailabilityOffering(t, db, nil, 30)
			bookingHours(t, db, pro, "09:00", "10:00")
			from := bookingClock().Add(67 * time.Minute)
			legacy := appointment.Appointment{ID: uuid.New(), ClientID: uuid.New(), ProfessionalID: pro, ServiceID: svc,
				StartTime: from, EndTime: from.Add(19 * time.Minute), Status: "scheduled"}
			if err := db.Create(&legacy); err != nil {
				t.Fatal(err)
			}
			var before appointment.Appointment
			if err := db.First(&before, "id = ?", legacy.ID); err != nil {
				t.Fatal(err)
			}
			listed := requestAvailability(router, availabilityRoute(pro.String(), svc.String(), "?date=2026-12-07"), token)
			var slots appointment_handler.AvailableSlotsResponse
			if err := json.Unmarshal(listed.Body.Bytes(), &slots); err != nil || listed.Code != 200 ||
				len(slots.StartTimes) != 1 || slots.StartTimes[0].Format(time.RFC3339) != "2026-12-07T09:30:00Z" {
				t.Fatalf("expected only the non-overlapping slot, got %d %s", listed.Code, listed.Body)
			}
			requireCustomerError(t, sendBooking(router, token, bookingBody(pro, svc, "2026-12-07T09:15:00Z")), 409, "slot_unavailable", "")
			bookingRows(t, db, 1, 0)
			var after appointment.Appointment
			if err := db.First(&after, "id = ?", legacy.ID); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(after, before) {
				t.Fatalf("legacy appointment changed: got %+v, want %+v", after, before)
			}
		})
	}
}

// SQLite contention is retryable and leaves no partial booking while another pool owns the write lock.
func TestRouter_ClassifiesSQLiteWriteContention(t *testing.T) {
	db, locker := bookingIntegrationPools(t, "sqlite")
	router := customerTestRouter(db, db, db, bookingClock)
	createCustomerFixture(t, db, "locked@example.test", "client")
	token := loginCustomerFixture(t, router, "locked@example.test")
	pro, svc := createAvailabilityOffering(t, db, nil, 30)
	bookingHours(t, db, pro, "09:00", "10:00")
	body := bookingBody(pro, svc, "2026-12-07T09:00:00Z")

	var contested *httptest.ResponseRecorder
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := locker.Transaction(ctx, func(tx repositories.DBClient) error {
		if err := tx.Create(&user.Professional{ID: uuid.New(), UserID: uuid.New(), Name: "Lock holder"}); err != nil {
			return err
		}
		contested = sendBooking(router, token, body)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	requireCustomerError(t, contested, 503, "unavailable", "")
	bookingRows(t, db, 0, 0)
	if response := sendBooking(router, token, body); response.Code != 201 {
		t.Fatalf("expected booking after lock cleared, got %d %s", response.Code, response.Body)
	}
	bookingRows(t, db, 1, 2)
}

// A provider-created service feeds customer booking and metadata edits preserve the reservation on both engines.
func TestRouter_ProviderServiceLifecycleOnBothDatabases(t *testing.T) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			db, reader := bookingIntegrationPools(t, engine)
			router := providerTestRouter(db, bookingClock)
			const providerEmail = "lifecycle-provider@example.test"
			const customerEmail = "lifecycle-customer@example.test"
			profile := createProviderProfile(t, db, createCustomerFixture(t, db, providerEmail, "professional"), nil)
			customerID := createCustomerFixture(t, db, customerEmail, "client")
			providerToken := loginCustomerFixture(t, router, providerEmail)
			customerToken := loginCustomerFixture(t, router, customerEmail)

			const offered = `{"name":"Consultation","description":"First visit","price":30,"duration_minutes":30}`
			created := providerRequest(router, http.MethodPost, providerServicesPath, providerToken, offered)
			var ownService provider_handler.OwnService
			if err := json.Unmarshal(created.Body.Bytes(), &ownService); err != nil ||
				created.Code != http.StatusCreated || ownService.ID == uuid.Nil || ownService.ProfessionalID != profile {
				t.Fatalf("expected newly created offering for provider %s, got %d %s (%v)", profile, created.Code, created.Body, err)
			}
			path := availabilityRoute(profile.String(), ownService.ID.String(), "?date=2026-12-07")
			beforeHours := requestAvailability(router, path, customerToken)
			bookingHours(t, db, profile, "09:00", "10:00")
			afterHours := requestAvailability(router, path, customerToken)
			start := bookingClock().Add(time.Hour)
			var available appointment_handler.AvailableSlotsResponse
			if err := json.Unmarshal(afterHours.Body.Bytes(), &available); err != nil || afterHours.Code != http.StatusOK ||
				!slices.EqualFunc(available.StartTimes, []time.Time{start, start.Add(15 * time.Minute), start.Add(30 * time.Minute)}, time.Time.Equal) {
				t.Fatalf("expected starts within the provider's configured hours, got %d %s (%v)", afterHours.Code, afterHours.Body, err)
			}
			var empty appointment_handler.AvailableSlotsResponse
			if err := json.Unmarshal(beforeHours.Body.Bytes(), &empty); err != nil || beforeHours.Code != http.StatusOK ||
				empty.StartTimes == nil || len(empty.StartTimes) != 0 {
				t.Fatalf("expected an empty array before the provider had hours, got %d %s (%v)", beforeHours.Code, beforeHours.Body, err)
			}

			booking := sendBooking(router, customerToken, bookingBody(profile, ownService.ID, start.Format(time.RFC3339)))
			var booked appointment.Appointment
			if err := json.Unmarshal(booking.Body.Bytes(), &booked); err != nil || booking.Code != http.StatusCreated ||
				booked.ID == uuid.Nil || booked.ClientID != customerID || booked.ServiceID != ownService.ID ||
				booked.ProfessionalID != profile || !booked.StartTime.Equal(start) ||
				!booked.EndTime.Equal(start.Add(30*time.Minute)) || booked.Status != "scheduled" {
				t.Fatalf("expected the customer booking for the new service, got %d %s (%v)", booking.Code, booking.Body, err)
			}
			checkReservation := func() appointment.Appointment {
				t.Helper()
				bookingRows(t, reader, 1, 2)
				var saved appointment.Appointment
				if err := reader.First(&saved, "id = ?", booked.ID); err != nil {
					t.Fatal(err)
				}
				var claims []appointment.Claim
				if err := reader.Find(&claims, "appointment_id = ?", booked.ID); err != nil {
					t.Fatal(err)
				}
				for _, bucket := range []time.Time{start, start.Add(15 * time.Minute)} {
					if !slices.Contains(claims, appointment.Claim{
						AppointmentID: booked.ID, ProfessionalID: profile, BucketStartUnix: bucket.Unix(),
					}) {
						t.Fatalf("missing expected booking claim for %s: %+v", bucket, claims)
					}
				}
				return saved
			}
			original := checkReservation()

			const replacement = `{"name":"Updated consultation","description":"","price":0}`
			updated := providerRequest(router, http.MethodPut, serviceDetailsPath(ownService.ID), providerToken, replacement)
			var details provider_handler.OwnService
			if err := json.Unmarshal(updated.Body.Bytes(), &details); err != nil || updated.Code != http.StatusOK ||
				details.ID != ownService.ID || details.ProfessionalID != profile || details.DurationMinutes != 30 ||
				details.Name != "Updated consultation" || details.Description != "" || details.Price != 0 {
				t.Fatalf("expected replacement with ownership and duration preserved, got %d %s (%v)", updated.Code, updated.Body, err)
			}
			if saved := checkReservation(); saved != original {
				t.Fatalf("details replacement changed the appointment: got %+v, want %+v", saved, original)
			}
		})
	}
}
