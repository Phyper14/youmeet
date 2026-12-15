package service

import (
	"errors"

	"github.com/google/uuid"
	"time"
)

type Service struct {
	ID                        uuid.UUID   `json:"id" gorm:"primaryKey;type:uuid"`
	Name                      string      `json:"name" gorm:"not null"`
	Description               string      `json:"description"`
	Duration                  int         `json:"duration" gorm:"not null"`
	Price                     float64     `json:"price" gorm:"not null"`
	IndependentProfessionalID *uuid.UUID  `json:"independent_professional_id,omitempty" gorm:"type:uuid"`
	ProfessionalIDs           []uuid.UUID `json:"professional_ids" gorm:"type:uuid[]"`
	CreatedAt                 time.Time   `json:"created_at" gorm:"autoCreateTime"`
}

var ErrOfferingNotFound = errors.New("bookable offering not found")

// BookableService contains the scalar service fields required for scheduling.
type BookableService struct {
	ID                        uuid.UUID
	IndependentProfessionalID *uuid.UUID
	Duration                  int
}
