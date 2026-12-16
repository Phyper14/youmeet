// provider_service.go
package services

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"youmeet/internal/core/domain/service"
	"youmeet/internal/core/domain/user"

	"github.com/google/uuid"
)

const ownedServicePageSize = 50

var ErrInvalidOwnedService = errors.New("invalid owned service")

type independentProfileFinder interface {
	FindIndependentByUserID(ctx context.Context, userID uuid.UUID) (uuid.UUID, error)
}

type IndependentOwner struct {
	profileID uuid.UUID
}

type ProviderService struct {
	profiles independentProfileFinder
	services service.OwnedRepository
}

func NewProviderService(profiles independentProfileFinder, services service.OwnedRepository) *ProviderService {
	return &ProviderService{profiles: profiles, services: services}
}

func (s *ProviderService) ResolveOwner(ctx context.Context, userID uuid.UUID) (IndependentOwner, error) {
	profileID, err := s.profiles.FindIndependentByUserID(ctx, userID)
	if err != nil {
		return IndependentOwner{}, err
	}
	if profileID == uuid.Nil {
		return IndependentOwner{}, user.ErrIndependentProfileRequired
	}
	return IndependentOwner{profileID: profileID}, nil
}

func (s *ProviderService) ListOwnServices(ctx context.Context, owner IndependentOwner, after *uuid.UUID) (service.OwnedPage, error) {
	if owner.profileID == uuid.Nil {
		return service.OwnedPage{}, user.ErrIndependentProfileRequired
	}
	items, err := s.services.ListOwned(ctx, owner.profileID, after, ownedServicePageSize+1)
	if err != nil {
		return service.OwnedPage{}, err
	}
	page := service.OwnedPage{Items: items}
	if len(items) > ownedServicePageSize {
		page.Items = items[:ownedServicePageSize]
		id := page.Items[ownedServicePageSize-1].ID
		page.NextAfter = &id
	}
	return page, nil
}

func (s *ProviderService) CreateOwnService(ctx context.Context, owner IndependentOwner, input service.CreateOwnedInput) (service.Owned, error) {
	if owner.profileID == uuid.Nil {
		return service.Owned{}, user.ErrIndependentProfileRequired
	}
	details, valid := normalizeOwnedDetails(input.Details)
	if !valid || !validOfferingDuration(input.DurationMinutes) {
		return service.Owned{}, ErrInvalidOwnedService
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return service.Owned{}, fmt.Errorf("generate service ID: %w", err)
	}
	owned := service.Owned{ID: id, ProfessionalID: owner.profileID, Details: details, DurationMinutes: input.DurationMinutes}
	if err := s.services.InsertOwned(ctx, owned); err != nil {
		return service.Owned{}, err
	}
	return owned, nil
}

func normalizeOwnedDetails(details service.OwnedDetails) (service.OwnedDetails, bool) {
	name := strings.TrimSpace(details.Name)
	if name == "" || !utf8.ValidString(details.Name) || utf8.RuneCountInString(details.Name) > 120 ||
		strings.ContainsRune(details.Name, 0) || !utf8.ValidString(details.Description) ||
		utf8.RuneCountInString(details.Description) > 500 || strings.ContainsRune(details.Description, 0) ||
		math.IsNaN(details.Price) || details.Price < 0 || details.Price > 1_000_000 {
		return service.OwnedDetails{}, false
	}
	details.Name = name
	return details, true
}

func (s *ProviderService) ReplaceOwnServiceDetails(ctx context.Context, owner IndependentOwner, serviceID uuid.UUID, details service.OwnedDetails) (service.Owned, error) {
	if owner.profileID == uuid.Nil {
		return service.Owned{}, user.ErrIndependentProfileRequired
	}
	details, valid := normalizeOwnedDetails(details)
	if !valid {
		return service.Owned{}, ErrInvalidOwnedService
	}
	return s.services.ReplaceOwnedDetails(ctx, owner.profileID, serviceID, details)
}
