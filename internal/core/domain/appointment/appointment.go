package appointment

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

var ErrSlotUnavailable = errors.New("slot unavailable")

type Appointment struct {
	ID             uuid.UUID `json:"id" gorm:"primaryKey;type:uuid"`
	ClientID       uuid.UUID `json:"client_id" gorm:"type:uuid;not null"`
	ProfessionalID uuid.UUID `json:"professional_id" gorm:"type:uuid;not null;index:idx_appointments_professional_status,priority:1"`
	ServiceID      uuid.UUID `json:"service_id" gorm:"type:uuid;not null"`
	StartTime      time.Time `json:"start_time" gorm:"not null"`
	EndTime        time.Time `json:"end_time" gorm:"not null"`
	Status         string    `json:"status" gorm:"not null;default:'scheduled';index:idx_appointments_professional_status,priority:2"`
	CreatedAt      time.Time `json:"created_at" gorm:"autoCreateTime"`
}

// Claim reserves one 15-minute bucket for an appointment.
type Claim struct {
	ProfessionalID  uuid.UUID `gorm:"primaryKey;type:uuid;not null"`
	BucketStartUnix int64     `gorm:"primaryKey;autoIncrement:false;not null"`
	AppointmentID   uuid.UUID `gorm:"type:uuid;not null"`
}

func (Claim) TableName() string { return "appointment_claims" }

type Availability struct {
	ID             uuid.UUID `json:"id" gorm:"primaryKey;type:uuid"`
	ProfessionalID uuid.UUID `json:"professional_id" gorm:"type:uuid;not null"`
	DayOfWeek      string    `json:"day_of_week" gorm:"not null"`
	StartTime      string    `json:"start_time" gorm:"not null"`
	EndTime        string    `json:"end_time" gorm:"not null"`
	CreatedAt      time.Time `json:"created_at" gorm:"autoCreateTime"`
}

// AvailableSlots describes the bookable starts on one UTC date.
type AvailableSlots struct {
	ProfessionalID  uuid.UUID
	ServiceID       uuid.UUID
	Date            time.Time
	DurationMinutes int
	StartTimes      []time.Time
}
