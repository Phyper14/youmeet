package appointment

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"youmeet/internal/core/domain/service"
	"youmeet/internal/core/domain/user"
)

var ErrScheduleTemporarilyUnavailable = errors.New("professional schedule temporarily unavailable")

type Repository interface {
	ListScheduled(ctx context.Context, professionalID uuid.UUID, from, to time.Time) ([]*Appointment, error)
	GetAppointmentByID(ctx context.Context, id uuid.UUID) (*Appointment, error)
	ListAppointments(ctx context.Context, clientID uuid.UUID) ([]*Appointment, error)
	ListByProfessional(ctx context.Context, professionalID uuid.UUID) ([]*Appointment, error)
}

type AvailabilityRepository interface {
	GetByProfessional(ctx context.Context, professionalID uuid.UUID) ([]*Availability, error)
}

type BookingScheduleReader interface {
	GetBookableService(ctx context.Context, id uuid.UUID) (service.BookableService, error)
	GetProfessionalByID(ctx context.Context, id uuid.UUID) (*user.Professional, error)
	GetByProfessional(ctx context.Context, professionalID uuid.UUID) ([]*Availability, error)
	ListScheduled(ctx context.Context, professionalID uuid.UUID, from, to time.Time) ([]*Appointment, error)
}

type BookingScheduleTx interface {
	BookingScheduleReader
	CreateAppointmentWithClaims(ctx context.Context, appointment *Appointment, bucketStarts []int64) error
}

type BookingScheduleStore interface {
	WithBooking(ctx context.Context, professionalID uuid.UUID, run func(BookingScheduleTx) error) error
}

const MaxWeeklyWindows = 28

var ErrScheduleRevisionConflict = errors.New("weekly availability revision conflict")

type WeeklyWindow struct {
	DayOfWeek string
	StartTime string
	EndTime   string
}

type WeeklySchedule struct {
	Revision string
	Windows  []WeeklyWindow
}

type WeeklyAvailabilityStore interface {
	ReadWeekly(ctx context.Context, professionalID uuid.UUID) (WeeklySchedule, error)
	ReplaceWeekly(ctx context.Context, accountID, professionalID uuid.UUID, expected, nextRevision string, windows []WeeklyWindow) (WeeklySchedule, error)
}
