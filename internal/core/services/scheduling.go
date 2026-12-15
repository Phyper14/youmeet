// scheduling.go
package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"youmeet/internal/core/domain/appointment"
	"youmeet/internal/core/domain/service"
)

const bookingGrid = 15 * time.Minute

var ErrBookingDateRange = errors.New("date outside booking horizon")

type workWindow struct {
	start, end time.Time
}

type bookableSchedule struct {
	duration  time.Duration
	windows   []workWindow
	scheduled []*appointment.Appointment
}

func bookingDate(date, now time.Time) (time.Time, error) {
	day := date.UTC().Truncate(24 * time.Hour)
	today := now.UTC().Truncate(24 * time.Hour)
	if day.Before(today) || !day.Before(today.AddDate(0, 0, 14)) {
		return time.Time{}, ErrBookingDateRange
	}
	return day, nil
}

func validOfferingDuration(duration int) bool {
	return duration >= 15 && duration <= 480 && duration%int(bookingGrid/time.Minute) == 0
}

func (s *BookingService) loadSchedule(ctx context.Context, professionalID, serviceID uuid.UUID, day time.Time) (bookableSchedule, error) {
	offering, err := s.serviceRepo.GetBookableService(ctx, serviceID)
	if err != nil {
		return bookableSchedule{}, fmt.Errorf("find service for booking: %w", err)
	}
	if offering.IndependentProfessionalID == nil || *offering.IndependentProfessionalID != professionalID ||
		!validOfferingDuration(offering.Duration) {
		return bookableSchedule{}, service.ErrOfferingNotFound
	}
	professional, err := s.professionalRepo.GetProfessionalByID(ctx, professionalID)
	if err != nil {
		return bookableSchedule{}, fmt.Errorf("find provider for booking: %w", err)
	}
	if professional == nil || professional.CompanyID != nil {
		return bookableSchedule{}, service.ErrOfferingNotFound
	}
	hours, err := s.availabilityRepo.GetByProfessional(ctx, professionalID)
	if err != nil {
		return bookableSchedule{}, fmt.Errorf("read provider schedule: %w", err)
	}
	windows, err := weeklyWindows(day, hours)
	if err != nil {
		return bookableSchedule{}, fmt.Errorf("interpret provider schedule: %w", err)
	}
	scheduled, err := s.appointmentRepo.ListScheduled(ctx, professionalID, day, day.AddDate(0, 0, 1))
	if err != nil {
		return bookableSchedule{}, fmt.Errorf("read occupied time: %w", err)
	}
	return bookableSchedule{duration: time.Duration(offering.Duration) * time.Minute, windows: windows, scheduled: scheduled}, nil
}

func weeklyWindows(day time.Time, hours []*appointment.Availability) ([]workWindow, error) {
	windows := make([]workWindow, 0, len(hours))
	for _, row := range hours {
		validDay := false
		for weekday := time.Sunday; weekday <= time.Saturday; weekday++ {
			if row.DayOfWeek == strings.ToLower(weekday.String()) {
				validDay = true
				break
			}
		}
		start, startErr := workingTime(day, row.StartTime, false)
		end, endErr := workingTime(day, row.EndTime, true)
		if !validDay || startErr != nil || endErr != nil || !end.After(start) {
			return nil, errors.New("invalid stored weekly working window")
		}
		if row.DayOfWeek == strings.ToLower(day.Weekday().String()) {
			windows = append(windows, workWindow{start: start, end: end})
		}
	}
	return windows, nil
}

func workingTime(day time.Time, raw string, allowMidnightEnd bool) (time.Time, error) {
	if raw == "24:00" && allowMidnightEnd {
		return day.AddDate(0, 0, 1), nil
	}
	parsed, err := time.Parse("15:04", raw)
	if err != nil || parsed.Format("15:04") != raw {
		return time.Time{}, errors.New("invalid working time")
	}
	return day.Add(time.Duration(parsed.Hour())*time.Hour + time.Duration(parsed.Minute())*time.Minute), nil
}

// IsBookingGridStart reports whether start is aligned to the booking grid.
func IsBookingGridStart(start time.Time) bool {
	return start.Equal(start.Truncate(bookingGrid))
}

func (schedule bookableSchedule) allows(start, now time.Time) bool {
	if !start.After(now) || !IsBookingGridStart(start) {
		return false
	}
	end := start.Add(schedule.duration)
	withinHours := false
	for _, window := range schedule.windows {
		if !start.Before(window.start) && !end.After(window.end) {
			withinHours = true
			break
		}
	}
	if !withinHours {
		return false
	}
	for _, existing := range schedule.scheduled {
		if existing.EndTime.After(existing.StartTime) && existing.StartTime.Before(end) && existing.EndTime.After(start) {
			return false
		}
	}
	return true
}

func (s *BookingService) ListAvailableSlots(ctx context.Context, professionalID, serviceID uuid.UUID, date time.Time) (appointment.AvailableSlots, error) {
	day, err := bookingDate(date, s.now())
	if err != nil {
		return appointment.AvailableSlots{}, err
	}
	schedule, err := s.loadSchedule(ctx, professionalID, serviceID, day)
	if err != nil {
		return appointment.AvailableSlots{}, err
	}
	now := s.now().UTC()
	starts := make([]time.Time, 0)
	for start := day; start.Before(day.AddDate(0, 0, 1)); start = start.Add(bookingGrid) {
		if schedule.allows(start, now) {
			starts = append(starts, start)
		}
	}
	return appointment.AvailableSlots{
		ProfessionalID: professionalID, ServiceID: serviceID, Date: day,
		DurationMinutes: int(schedule.duration / time.Minute), StartTimes: starts,
	}, nil
}
