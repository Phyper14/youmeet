// provider_handler.go
package provider_handler

import (
	"errors"
	"net/http"
	"net/url"
	"youmeet/internal/adapters/handlers"
	"youmeet/internal/adapters/handlers/auth_handler"
	"youmeet/internal/core/domain/service"
	"youmeet/internal/core/domain/user"
	"youmeet/internal/core/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type Handler struct {
	providerService *services.ProviderService
}

func NewHandler(providerService *services.ProviderService) *Handler {
	return &Handler{providerService: providerService}
}

// ListOwnServices returns the caller's own service catalog.
// @Summary List the authenticated independent professional's services
// @ID listOwnServices
// @Tags ProviderServices
// @Produce json
// @Security BearerAuth
// @Param after query string false "Pagination cursor" format(uuid)
// @Success 200 {object} OwnedServicePage
// @Header 200 {string} Cache-Control "no-store"
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Header 401 {string} WWW-Authenticate "Bearer"
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 503 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Router /professionals/me/services [get]
func (h *Handler) ListOwnServices(c *gin.Context) {
	const operation = "listOwnServices"
	owner, ok := h.resolveOwner(c, operation)
	if !ok {
		return
	}
	after, valid := parseCursor(c.Request.URL.RawQuery)
	if !valid {
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Invalid service cursor")
		return
	}
	page, err := h.providerService.ListOwnServices(c.Request.Context(), owner, after)
	if err != nil {
		handlers.WriteStorageError(c, operation, err)
		return
	}
	items := make([]OwnService, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, ownedService(item))
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, OwnedServicePage{Items: items, NextAfter: page.NextAfter})
}

func (h *Handler) resolveOwner(c *gin.Context, operation string) (services.IndependentOwner, bool) {
	ctx := c.Request.Context()
	userID, ok := auth_handler.ProfessionalUserID(ctx)
	if !ok {
		handlers.WriteError(c, operation, http.StatusForbidden, "forbidden", "Independent professional access required")
		return services.IndependentOwner{}, false
	}
	owner, err := h.providerService.ResolveOwner(ctx, userID)
	switch {
	case errors.Is(err, user.ErrIndependentProfileRequired):
		handlers.WriteError(c, operation, http.StatusForbidden, "forbidden", "Independent professional access required")
	case err != nil:
		handlers.WriteStorageError(c, operation, err)
	default:
		return owner, true
	}
	return services.IndependentOwner{}, false
}

func parseCursor(raw string) (*uuid.UUID, bool) {
	query, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	if len(query) == 0 {
		return nil, true
	}
	after := query["after"]
	if len(query) != 1 || len(after) != 1 {
		return nil, false
	}
	id, ok := handlers.ParseUUID(after[0])
	if !ok {
		return nil, false
	}
	return &id, true
}

// CreateOwnService creates an offering using the caller's independent profile.
// @Summary Create a service for the authenticated independent professional
// @ID createOwnService
// @Tags ProviderServices
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param offering body CreateOwnServiceRequest true "Service details and duration"
// @Success 201 {object} OwnService
// @Header 201 {string} Cache-Control "no-store"
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Header 401 {string} WWW-Authenticate "Bearer"
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 503 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Router /professionals/me/services [post]
func (h *Handler) CreateOwnService(c *gin.Context) {
	const operation = "createOwnService"
	owner, ok := h.resolveOwner(c, operation)
	if !ok {
		return
	}
	var req CreateOwnServiceRequest
	if err := handlers.DecodeJSON(c, &req, "name", "description", "price", "duration_minutes"); err != nil {
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Invalid service")
		return
	}
	owned, err := h.providerService.CreateOwnService(c.Request.Context(), owner, service.CreateOwnedInput{
		Details: req.details(), DurationMinutes: *req.DurationMinutes,
	})
	switch {
	case errors.Is(err, services.ErrInvalidOwnedService):
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Invalid service")
	case err != nil:
		handlers.WriteStorageError(c, operation, err)
	default:
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusCreated, ownedService(owned))
	}
}

// ReplaceOwnServiceDetails replaces the customer-facing metadata of an owned offering.
// @Summary Replace customer-facing details of an owned service
// @ID replaceOwnServiceDetails
// @Tags ProviderServices
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param serviceId path string true "Service UUID" format(uuid)
// @Param details body OwnServiceDetailsRequest true "Replacement service details"
// @Success 200 {object} OwnService
// @Header 200 {string} Cache-Control "no-store"
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Header 401 {string} WWW-Authenticate "Bearer"
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Failure 503 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Router /professionals/me/services/{serviceId}/details [put]
func (h *Handler) ReplaceOwnServiceDetails(c *gin.Context) {
	const operation = "replaceOwnServiceDetails"
	owner, ok := h.resolveOwner(c, operation)
	if !ok {
		return
	}
	id, valid := handlers.ParseUUID(c.Param("serviceId"))
	var req OwnServiceDetailsRequest
	if !valid || handlers.DecodeJSON(c, &req, "name", "description", "price") != nil {
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Invalid service")
		return
	}
	owned, err := h.providerService.ReplaceOwnServiceDetails(c.Request.Context(), owner, id, req.details())
	switch {
	case errors.Is(err, services.ErrInvalidOwnedService):
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Invalid service")
	case errors.Is(err, service.ErrOfferingNotFound):
		handlers.WriteError(c, operation, http.StatusNotFound, "offering_not_found", "Offering not found")
	case err != nil:
		handlers.WriteStorageError(c, operation, err)
	default:
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, ownedService(owned))
	}
}
