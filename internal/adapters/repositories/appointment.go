package repositories

import (
	"context"
	"fmt"
	"time"

	"youmeet/internal/core/domain/appointment"

	"github.com/google/uuid"
)

type AppointmentRepository struct {
	db DBClient
}

func NewAppointmentRepository(db DBClient) *AppointmentRepository {
	return &AppointmentRepository{db: db}
}

type bookingScheduleTx struct {
	*AppointmentRepository
	*AvailabilityRepository
	*ProfessionalRepository
	*ServiceRepository
	professionalID uuid.UUID
}

func (r *AppointmentRepository) WithBooking(ctx context.Context, professionalID uuid.UUID, run func(appointment.BookingScheduleTx) error) error {
	return WithProfessionalScheduleWrite(ctx, r.db, professionalID, func(tx DBClient) error {
		return run(bookingScheduleTx{
			AppointmentRepository:  NewAppointmentRepository(tx),
			AvailabilityRepository: NewAvailabilityRepository(tx),
			ProfessionalRepository: NewProfessionalRepository(tx),
			ServiceRepository:      NewServiceRepository(tx),
			professionalID:         professionalID,
		})
	})
}

func (tx bookingScheduleTx) CreateAppointmentWithClaims(ctx context.Context, appt *appointment.Appointment, bucketStarts []int64) error {
	if appt.ProfessionalID != tx.professionalID {
		return fmt.Errorf("appointment professional does not match schedule guard")
	}
	return createAppointmentWithClaims(tx.AppointmentRepository.db.WithContext(ctx), appt, bucketStarts)
}

func createAppointmentWithClaims(tx DBClient, appt *appointment.Appointment, bucketStarts []int64) error {
	claims := make([]appointment.Claim, len(bucketStarts))
	for i, start := range bucketStarts {
		claims[i] = appointment.Claim{
			ProfessionalID:  appt.ProfessionalID,
			BucketStartUnix: start,
			AppointmentID:   appt.ID,
		}
	}
	if err := tx.Create(appt); err != nil {
		return fmt.Errorf("create appointment: %w", err)
	}
	count, err := tx.InsertOnConflict(&claims, []string{"professional_id", "bucket_start_unix"}, nil)
	if err != nil {
		return fmt.Errorf("create appointment claims: %w", err)
	}
	// A short insert can already have written other claims in this batch.
	if count != int64(len(claims)) {
		return appointment.ErrSlotUnavailable
	}
	return nil
}

func (r *AppointmentRepository) GetAppointmentByID(ctx context.Context, id uuid.UUID) (*appointment.Appointment, error) {
	var appt appointment.Appointment
	err := r.db.First(&appt, "id = ?", id)
	return &appt, err
}

func (r *AppointmentRepository) ListAppointments(ctx context.Context, clientID uuid.UUID) ([]*appointment.Appointment, error) {
	var appointments []*appointment.Appointment
	if err := r.db.WithContext(ctx).Find(&appointments, "client_id = ?", clientID); err != nil {
		return nil, fmt.Errorf("list customer appointments: %w", err)
	}
	return appointments, nil
}

func (r *AppointmentRepository) ListByProfessional(ctx context.Context, professionalID uuid.UUID) ([]*appointment.Appointment, error) {
	var appointments []*appointment.Appointment
	err := r.db.Find(&appointments, "professional_id = ?", professionalID)
	return appointments, err
}

type AvailabilityRepository struct {
	db DBClient
}

func NewAvailabilityRepository(db DBClient) *AvailabilityRepository {
	return &AvailabilityRepository{db: db}
}

func (r *AvailabilityRepository) GetByProfessional(ctx context.Context, professionalID uuid.UUID) ([]*appointment.Availability, error) {
	var availabilities []*appointment.Availability
	if err := r.db.WithContext(ctx).Find(&availabilities, "professional_id = ?", professionalID); err != nil {
		return nil, fmt.Errorf("read weekly availability: %w", err)
	}
	return availabilities, nil
}

func (r *AppointmentRepository) ListScheduled(ctx context.Context, professionalID uuid.UUID, from, to time.Time) ([]*appointment.Appointment, error) {
	db := r.db.WithContext(ctx).Where("professional_id = ? AND status = ?", professionalID, "scheduled")
	if db.DialectName() == "sqlite" {
		// Bound conservatively because SQLite's Julian-day conversion rounds fractions.
		db = db.Where("julianday(start_time) <= julianday(?) AND julianday(end_time) >= julianday(?)",
			to.UTC().Add(time.Second), from.UTC().Add(-time.Second))
	} else {
		db = db.Where("start_time < ? AND end_time > ?", to.UTC(), from.UTC())
	}
	var appointments []*appointment.Appointment
	if err := db.Find(&appointments); err != nil {
		return nil, fmt.Errorf("list scheduled intervals: %w", err)
	}
	return appointments, nil
}
