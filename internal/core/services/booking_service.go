package services

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"time"
	"youmeet/internal/core/domain/appointment"
	"youmeet/internal/core/domain/service"
	"youmeet/internal/core/domain/user"
)

type professionalReader interface {
	GetProfessionalByID(context.Context, uuid.UUID) (*user.Professional, error)
}

type BookingService struct {
	appointmentRepo  appointment.Repository
	serviceRepo      service.Repository
	professionalRepo professionalReader
	availabilityRepo appointment.AvailabilityRepository
	now              func() time.Time
}

func NewBookingService(appointmentRepo appointment.Repository, serviceRepo service.Repository, professionalRepo professionalReader, availabilityRepo appointment.AvailabilityRepository, now func() time.Time) *BookingService {
	return &BookingService{
		appointmentRepo:  appointmentRepo,
		serviceRepo:      serviceRepo,
		professionalRepo: professionalRepo,
		availabilityRepo: availabilityRepo,
		now:              now,
	}
}

func (s *BookingService) BookAppointment(ctx context.Context, clientID, professionalID, serviceID uuid.UUID, start time.Time) (*appointment.Appointment, error) {
	start = start.UTC()
	day, err := bookingDate(start, s.now())
	if err != nil {
		return nil, err
	}
	schedule, err := s.loadSchedule(ctx, professionalID, serviceID, day)
	if err != nil {
		return nil, fmt.Errorf("load booking schedule: %w", err)
	}
	now := s.now().UTC()
	if !schedule.allows(start, now) {
		return nil, appointment.ErrSlotUnavailable
	}

	appt := &appointment.Appointment{
		ID: uuid.New(), ClientID: clientID, ProfessionalID: professionalID, ServiceID: serviceID,
		StartTime: start, EndTime: start.Add(schedule.duration), Status: "scheduled", CreatedAt: now,
	}
	buckets := make([]int64, 0, schedule.duration/bookingGrid)
	for bucket := start; bucket.Before(appt.EndTime); bucket = bucket.Add(bookingGrid) {
		buckets = append(buckets, bucket.Unix())
	}
	if err := s.appointmentRepo.CreateAppointmentWithClaims(ctx, appt, buckets); err != nil {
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
