package repositories

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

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

type ownedServiceRow struct {
	ID             uuid.UUID
	ProfessionalID uuid.UUID `gorm:"column:independent_professional_id"`
	Name           string
	Description    *string
	Price          float64
	Duration       int
	CreatedAt      time.Time `gorm:"autoCreateTime"`
}

func (ownedServiceRow) TableName() string { return "services" }

var ownedServiceColumns = []string{"id", "independent_professional_id", "name", "description", "price", "duration"}

func (row ownedServiceRow) owned() service.Owned {
	details := service.OwnedDetails{Name: row.Name, Price: row.Price}
	if row.Description != nil {
		details.Description = *row.Description
	}
	return service.Owned{ID: row.ID, ProfessionalID: row.ProfessionalID, Details: details, DurationMinutes: row.Duration}
}

func (r *ServiceRepository) ListOwned(ctx context.Context, professionalID uuid.UUID, after *uuid.UUID, limit int) ([]service.Owned, error) {
	query := r.db.WithContext(ctx).Where("independent_professional_id = ?", professionalID)
	if after != nil {
		query = query.Where("id > ?", *after)
	}
	var rows []ownedServiceRow
	if err := query.SelectColumns(ownedServiceColumns).FindIDPage(&rows, limit); err != nil {
		return nil, fmt.Errorf("list owned services: %w", err)
	}
	items := make([]service.Owned, 0, len(rows))
	for _, row := range rows {
		if row.ID == uuid.Nil || math.IsNaN(row.Price) || math.IsInf(row.Price, 0) {
			return nil, errors.New("list owned services: stored row has an invalid ID or price")
		}
		items = append(items, row.owned())
	}
	return items, nil
}

func (r *ServiceRepository) InsertOwned(ctx context.Context, owned service.Owned) error {
	row := ownedServiceRow{
		ID: owned.ID, ProfessionalID: owned.ProfessionalID, Name: owned.Details.Name,
		Description: &owned.Details.Description, Price: owned.Details.Price, Duration: owned.DurationMinutes,
	}
	if err := r.db.WithContext(ctx).Create(&row); err != nil {
		return fmt.Errorf("insert owned service: %w", err)
	}
	return nil
}

func (r *ServiceRepository) ReplaceOwnedDetails(ctx context.Context, professionalID, id uuid.UUID, details service.OwnedDetails) (service.Owned, error) {
	var row ownedServiceRow
	err := r.db.Transaction(ctx, func(tx DBClient) error {
		scope := func() DBClient {
			return tx.Where("independent_professional_id = ?", professionalID).Where("id = ?", id)
		}
		affected, err := scope().UpdateFields(&ownedServiceRow{}, map[string]any{
			"name": details.Name, "description": details.Description, "price": details.Price,
		})
		if err != nil {
			return fmt.Errorf("replace owned service details: %w", err)
		}
		if affected == 0 {
			return service.ErrOfferingNotFound
		}
		if affected != 1 {
			return fmt.Errorf("replace owned service details: expected one affected row, got %d", affected)
		}
		if err := scope().SelectColumns(ownedServiceColumns).First(&row); err != nil {
			return fmt.Errorf("read replaced service: %w", err)
		}
		return nil
	})
	if err != nil {
		return service.Owned{}, err
	}
	return row.owned(), nil
}
