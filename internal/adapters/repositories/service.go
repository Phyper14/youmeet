package repositories

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"youmeet/internal/core/domain/service"
)

type ServiceRepository struct {
	db DBClient
}

func NewServiceRepository(db DBClient) *ServiceRepository {
	return &ServiceRepository{db: db}
}

func (r *ServiceRepository) CreateService(ctx context.Context, svc *service.Service) error {
	return r.db.Create(svc)
}

func (r *ServiceRepository) GetServiceByID(ctx context.Context, id uuid.UUID) (*service.Service, error) {
	var svc service.Service
	err := r.db.First(&svc, "id = ?", id)
	return &svc, err
}

func (r *ServiceRepository) ListServices(ctx context.Context) ([]*service.Service, error) {
	var services []*service.Service
	err := r.db.Find(&services)
	return services, err
}

type bookableServiceRow service.BookableService

func (bookableServiceRow) TableName() string { return "services" }

func (r *ServiceRepository) GetBookableService(ctx context.Context, id uuid.UUID) (service.BookableService, error) {
	var row bookableServiceRow
	if err := r.db.WithContext(ctx).First(&row, "id = ?", id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return service.BookableService{}, service.ErrOfferingNotFound
		}
		return service.BookableService{}, fmt.Errorf("read bookable service: %w", err)
	}
	return service.BookableService(row), nil
}
