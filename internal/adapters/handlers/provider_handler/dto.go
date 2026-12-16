// dto.go
package provider_handler

import (
	"youmeet/internal/core/domain/service"

	"github.com/google/uuid"
)

type OwnService struct {
	ID              uuid.UUID `json:"id" format:"uuid" swaggertype:"string"`
	ProfessionalID  uuid.UUID `json:"professional_id" format:"uuid" swaggertype:"string"`
	Name            string    `json:"name"`
	Description     string    `json:"description"`
	Price           float64   `json:"price"`
	DurationMinutes int       `json:"duration_minutes"`
}

type OwnedServicePage struct {
	Items     []OwnService `json:"items"`
	NextAfter *uuid.UUID   `json:"next_after" format:"uuid" swaggertype:"string" extensions:"x-nullable"`
}

func ownedService(owned service.Owned) OwnService {
	return OwnService{
		ID: owned.ID, ProfessionalID: owned.ProfessionalID, Name: owned.Details.Name,
		Description: owned.Details.Description, Price: owned.Details.Price, DurationMinutes: owned.DurationMinutes,
	}
}

type OwnServiceDetailsRequest struct {
	Name        *string  `json:"name" binding:"required" minLength:"1" maxLength:"120"`
	Description *string  `json:"description" binding:"required" maxLength:"500"`
	Price       *float64 `json:"price" binding:"required" minimum:"0" maximum:"1000000"`
}

type CreateOwnServiceRequest struct {
	OwnServiceDetailsRequest
	DurationMinutes *int `json:"duration_minutes" binding:"required" minimum:"15" maximum:"480"`
}

func (req OwnServiceDetailsRequest) details() service.OwnedDetails {
	return service.OwnedDetails{Name: *req.Name, Description: *req.Description, Price: *req.Price}
}
