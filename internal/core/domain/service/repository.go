package service

import (
	"context"

	"github.com/google/uuid"
)

type Repository interface {
	GetBookableService(ctx context.Context, id uuid.UUID) (BookableService, error)
	CreateService(ctx context.Context, service *Service) error
	GetServiceByID(ctx context.Context, id uuid.UUID) (*Service, error)
	ListServices(ctx context.Context) ([]*Service, error)
}

type OwnedRepository interface {
	ListOwned(ctx context.Context, professionalID uuid.UUID, after *uuid.UUID, limit int) ([]Owned, error)
	InsertOwned(ctx context.Context, owned Owned) error
	ReplaceOwnedDetails(ctx context.Context, professionalID, id uuid.UUID, details OwnedDetails) (Owned, error)
}
