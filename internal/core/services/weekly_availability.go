// weekly_availability.go
package services

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"youmeet/internal/core/domain/appointment"
	"youmeet/internal/core/domain/user"
)

var ErrInvalidWeeklyAvailability = errors.New("invalid weekly availability")

type WeeklyAvailabilityService struct {
	store appointment.WeeklyAvailabilityStore
}

func NewWeeklyAvailabilityService(store appointment.WeeklyAvailabilityStore) *WeeklyAvailabilityService {
	return &WeeklyAvailabilityService{store: store}
}

func (s *WeeklyAvailabilityService) ReadWeekly(ctx context.Context, owner IndependentOwner) (appointment.WeeklySchedule, error) {
	if owner.profileID == uuid.Nil {
		return appointment.WeeklySchedule{}, user.ErrIndependentProfileRequired
	}
	week, err := s.store.ReadWeekly(ctx, owner.profileID)
	if err != nil {
		return appointment.WeeklySchedule{}, fmt.Errorf("read weekly availability: %w", err)
	}
	windows, valid := canonicalWeeklyWindows(week.Windows)
	if !valid || !validScheduleRevision(week.Revision) {
		return appointment.WeeklySchedule{}, errors.New("stored weekly availability is invalid")
	}
	week.Windows = windows
	return week, nil
}

func (s *WeeklyAvailabilityService) ReplaceWeekly(ctx context.Context, accountID uuid.UUID, owner IndependentOwner, expected string, windows []appointment.WeeklyWindow) (appointment.WeeklySchedule, error) {
	if owner.profileID == uuid.Nil || accountID == uuid.Nil {
		return appointment.WeeklySchedule{}, user.ErrIndependentProfileRequired
	}
	canonical, valid := canonicalWeeklyWindows(windows)
	if !valid || !validScheduleRevision(expected) {
		return appointment.WeeklySchedule{}, ErrInvalidWeeklyAvailability
	}
	nextRevision, err := uuid.NewRandom()
	if err != nil {
		return appointment.WeeklySchedule{}, fmt.Errorf("generate weekly availability revision: %w", err)
	}
	week, err := s.store.ReplaceWeekly(ctx, accountID, owner.profileID, expected, nextRevision.String(), canonical)
	if err != nil {
		return appointment.WeeklySchedule{}, fmt.Errorf("replace weekly availability: %w", err)
	}
	return week, nil
}

func validScheduleRevision(revision string) bool {
	if revision == "0" {
		return true
	}
	id, err := uuid.Parse(revision)
	return err == nil && id.Version() == 4 && id.Variant() == uuid.RFC4122 && id.String() == revision
}

func canonicalWeeklyWindows(windows []appointment.WeeklyWindow) ([]appointment.WeeklyWindow, bool) {
	if len(windows) > appointment.MaxWeeklyWindows {
		return nil, false
	}
	day := time.Date(2000, time.January, 3, 0, 0, 0, 0, time.UTC)
	canonical := slices.Clone(windows)
	if canonical == nil {
		canonical = []appointment.WeeklyWindow{}
	}
	for _, window := range canonical {
		start, startErr := workingTime(day, window.StartTime, false)
		end, endErr := workingTime(day, window.EndTime, true)
		if weekdayOrder(window.DayOfWeek) == -1 || startErr != nil || endErr != nil || !end.After(start) {
			return nil, false
		}
	}
	slices.SortFunc(canonical, func(a, b appointment.WeeklyWindow) int {
		if order := cmp.Compare(weekdayOrder(a.DayOfWeek), weekdayOrder(b.DayOfWeek)); order != 0 {
			return order
		}
		return cmp.Compare(a.StartTime, b.StartTime)
	})
	for i := 1; i < len(canonical); i++ {
		previous, current := canonical[i-1], canonical[i]
		if previous.DayOfWeek == current.DayOfWeek && current.StartTime < previous.EndTime {
			return nil, false
		}
	}
	return canonical, true
}

func weekdayOrder(day string) int {
	for index := range 7 {
		weekday := time.Weekday((index + int(time.Monday)) % 7)
		if day == strings.ToLower(weekday.String()) {
			return index
		}
	}
	return -1
}
