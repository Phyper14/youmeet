// scheduling_test.go
package services

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"youmeet/internal/core/domain/appointment"
	"youmeet/internal/core/domain/service"
	"youmeet/internal/core/domain/user"
)

type availabilityAppointments struct {
	appointment.Repository
	rows []*appointment.Appointment
}

func (r availabilityAppointments) ListScheduled(_ context.Context, _ uuid.UUID, from, to time.Time) ([]*appointment.Appointment, error) {
	result := make([]*appointment.Appointment, 0, len(r.rows))
	for _, row := range r.rows {
		if row.StartTime.Before(to) && row.EndTime.After(from) {
			result = append(result, row)
		}
	}
	return result, nil
}

type appointmentOfferings struct {
	service.Repository
	offering service.BookableService
}

func (r appointmentOfferings) GetBookableService(context.Context, uuid.UUID) (service.BookableService, error) {
	return r.offering, nil
}

type independentProfessional struct {
	profile user.Professional
}

func (r independentProfessional) GetProfessionalByID(context.Context, uuid.UUID) (*user.Professional, error) {
	return &r.profile, nil
}

type configuredHours struct {
	appointment.AvailabilityRepository
	rows []*appointment.Availability
}

func (r configuredHours) GetByProfessional(context.Context, uuid.UUID) ([]*appointment.Availability, error) {
	return r.rows, nil
}

// The shared grid must reject off-grid and fractional starts.
func TestIsBookingGridStart_PreservesQuarterHourAlignment(t *testing.T) {
	tests := []struct {
		name string
		give time.Time
		want bool
	}{
		{"on the hour", time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC), true},
		{"quarter past", time.Date(2026, 12, 7, 9, 15, 0, 0, time.UTC), true},
		{"half past", time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC), true},
		{"quarter to", time.Date(2026, 12, 7, 9, 45, 0, 0, time.UTC), true},
		{"off-grid minute", time.Date(2026, 12, 7, 9, 1, 0, 0, time.UTC), false},
		{"off-grid second", time.Date(2026, 12, 7, 9, 15, 1, 0, time.UTC), false},
		{"off-grid nanosecond", time.Date(2026, 12, 7, 9, 15, 0, 1, time.UTC), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := IsBookingGridStart(tt.give); got != tt.want {
				t.Errorf("IsBookingGridStart(%s) = %t, want %t", tt.give.Format(time.RFC3339Nano), got, tt.want)
			}
		})
	}
}

// UTC windows and half-open intervals determine exactly which starts a customer can select.
func TestBookingService_EnumeratesWorkingStarts(t *testing.T) {
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	midnight := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	professionalID, serviceID := uuid.New(), uuid.New()
	legacyZone := time.FixedZone("legacy", -3*60*60)
	booking := NewBookingService(
		availabilityAppointments{rows: []*appointment.Appointment{{
			ProfessionalID: professionalID,
			StartTime:      time.Date(2026, 12, 7, 6, 45, 0, 0, legacyZone),
			EndTime:        time.Date(2026, 12, 7, 7, 0, 0, 0, legacyZone),
		}}},
		appointmentOfferings{offering: service.BookableService{ID: serviceID, IndependentProfessionalID: &professionalID, Duration: 30}},
		independentProfessional{profile: user.Professional{ID: professionalID}},
		configuredHours{rows: []*appointment.Availability{
			{DayOfWeek: "monday", StartTime: "10:00", EndTime: "11:00"},
			{DayOfWeek: "monday", StartTime: "08:00", EndTime: "10:00"},
			{DayOfWeek: "monday", StartTime: "08:00", EndTime: "10:00"},
			{DayOfWeek: "sunday", StartTime: "23:00", EndTime: "24:00"},
		}},
		nil,
		func() time.Time { return now },
	)
	cases := []struct {
		name   string
		date   time.Time
		starts []time.Time
	}{
		{"today", midnight, []time.Time{
			time.Date(2026, 12, 7, 9, 15, 0, 0, time.UTC),
			time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC),
			time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC),
			time.Date(2026, 12, 7, 10, 30, 0, 0, time.UTC),
		}},
		{"day 13", midnight.AddDate(0, 0, 13), []time.Time{
			time.Date(2026, 12, 20, 23, 0, 0, 0, time.UTC),
			time.Date(2026, 12, 20, 23, 15, 0, 0, time.UTC),
			time.Date(2026, 12, 20, 23, 30, 0, 0, time.UTC),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := booking.ListAvailableSlots(context.Background(), professionalID, serviceID, tc.date)
			if err != nil || !slices.EqualFunc(got.StartTimes, tc.starts, time.Time.Equal) || got.DurationMinutes != 30 {
				t.Fatalf("want starts %v, got %v for duration %d: %v", tc.starts, got.StartTimes, got.DurationMinutes, err)
			}
		})
	}

	t.Run("start elapsed during schedule reads", func(t *testing.T) {
		now = time.Date(2026, 12, 7, 10, 29, 59, 0, time.UTC)
		booking.now = func() time.Time {
			sample := now
			now = time.Date(2026, 12, 7, 10, 30, 0, 0, time.UTC)
			return sample
		}
		got, err := booking.ListAvailableSlots(context.Background(), professionalID, serviceID, midnight)
		if err != nil || len(got.StartTimes) != 0 {
			t.Fatalf("want no starts after the final slot elapsed, got %v: %v", got.StartTimes, err)
		}
	})
}
