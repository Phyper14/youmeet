package services

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"youmeet/internal/core/domain/appointment"
	"youmeet/internal/core/domain/service"
	"youmeet/internal/core/domain/user"
)

type professionalReader interface {
	GetProfessionalByID(context.Context, uuid.UUID) (*user.Professional, error)
}

type bookableOfferingReader interface {
	GetBookableService(context.Context, uuid.UUID) (service.BookableService, error)
}

type advisoryScheduleReaders struct {
	appointment.Repository
	bookableOfferingReader
	professionalReader
	appointment.AvailabilityRepository
}

type BookingService struct {
	appointmentRepo appointment.Repository
	advisoryReaders appointment.BookingScheduleReader
	bookingStore    appointment.BookingScheduleStore
	now             func() time.Time
}

// BookAppointmentInput identifies the customer, offering, and requested start.
type BookAppointmentInput struct {
	ClientID       uuid.UUID
	ProfessionalID uuid.UUID
	ServiceID      uuid.UUID
	Start          time.Time
}

func NewBookingService(appointmentRepo appointment.Repository, serviceRepo bookableOfferingReader, professionalRepo professionalReader, availabilityRepo appointment.AvailabilityRepository, bookingStore appointment.BookingScheduleStore, now func() time.Time) *BookingService {
	return &BookingService{
		appointmentRepo: appointmentRepo,
		advisoryReaders: advisoryScheduleReaders{appointmentRepo, serviceRepo, professionalRepo, availabilityRepo},
		bookingStore:    bookingStore,
		now:             now,
	}
}

func (s *BookingService) BookAppointment(ctx context.Context, input BookAppointmentInput) (*appointment.Appointment, error) {
	start := input.Start.UTC()
	if _, err := bookingDate(start, s.now()); err != nil {
		return nil, err
	}

	var appt *appointment.Appointment
	err := s.bookingStore.WithBooking(ctx, input.ProfessionalID, func(tx appointment.BookingScheduleTx) error {
		day, err := bookingDate(start, s.now())
		if err != nil {
			return err
		}
		schedule, err := loadSchedule(ctx, tx, input.ProfessionalID, input.ServiceID, day)
		if err != nil {
			return fmt.Errorf("load booking schedule: %w", err)
		}
		now := s.now().UTC()
		if !schedule.allows(start, now) {
			return appointment.ErrSlotUnavailable
		}

		appt = &appointment.Appointment{
			ID: uuid.New(), ClientID: input.ClientID, ProfessionalID: input.ProfessionalID, ServiceID: input.ServiceID,
			StartTime: start, EndTime: start.Add(schedule.duration), Status: "scheduled", CreatedAt: now,
		}
		buckets := make([]int64, 0, schedule.duration/bookingGrid)
		for bucket := start; bucket.Before(appt.EndTime); bucket = bucket.Add(bookingGrid) {
			buckets = append(buckets, bucket.Unix())
		}
		return tx.CreateAppointmentWithClaims(ctx, appt, buckets)
	})
	if err != nil {
		return nil, fmt.Errorf("reserve appointment: %w", err)
	}
	return appt, nil
}

func (s *BookingService) GetAppointments(ctx context.Context, clientID uuid.UUID) ([]*appointment.Appointment, error) {
	return s.appointmentRepo.ListAppointments(ctx, clientID)
}

func (s *BookingService) GetAppointmentsByProfessional(ctx context.Context, professionalID uuid.UUID) ([]*appointment.Appointment, error) {
	return s.appointmentRepo.ListByProfessional(ctx, professionalID)
}
