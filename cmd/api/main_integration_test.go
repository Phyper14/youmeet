// main_integration_test.go
//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"youmeet/internal/adapters/handlers/appointment_handler"
	"youmeet/internal/adapters/repositories"
	"youmeet/internal/core/domain/appointment"
	"youmeet/internal/core/domain/service"
	"youmeet/internal/core/domain/user"
	"youmeet/internal/infra/database"
	"youmeet/internal/testsupport"
)

func bookingIntegrationPools(t *testing.T, engine string) (repositories.DBClient, repositories.DBClient) {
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
	first := connect()
	if err := migrate(first); err != nil {
		t.Fatal(err)
	}
	return first, connect()
}

type simultaneousBookingWrite struct {
	repositories.DBClient
	beforeWrite func(context.Context) error
}

func (db simultaneousBookingWrite) Transaction(ctx context.Context, run func(repositories.DBClient) error) error {
	if err := db.beforeWrite(ctx); err != nil {
		return err
	}
	return db.DBClient.Transaction(ctx, run)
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
			listed := requestAvailability(router, availabilityRoute(pro.String(), svc.String(), "?date=2026-12-07"), token)
			var slots appointment_handler.AvailableSlotsResponse
			if err := json.Unmarshal(listed.Body.Bytes(), &slots); err != nil || listed.Code != 200 ||
				len(slots.StartTimes) != 1 || slots.StartTimes[0].Format(time.RFC3339) != "2026-12-07T09:30:00Z" {
				t.Fatalf("expected only the non-overlapping slot, got %d %s", listed.Code, listed.Body)
			}
			requireCustomerError(t, sendBooking(router, token, bookingBody(pro, svc, "2026-12-07T09:15:00Z")), 409, "slot_unavailable", "")
			bookingRows(t, db, 1, 0)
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
