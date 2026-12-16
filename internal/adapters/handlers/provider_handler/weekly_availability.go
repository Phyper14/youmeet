// weekly_availability.go
package provider_handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"youmeet/internal/adapters/handlers"
	"youmeet/internal/adapters/handlers/auth_handler"
	"youmeet/internal/core/domain/appointment"
	"youmeet/internal/core/domain/user"
	"youmeet/internal/core/services"
)

type WeeklyAvailabilityHandler struct {
	provider *Handler
	weekly   *services.WeeklyAvailabilityService
}

type WeeklyAvailability struct {
	Revision string                     `json:"revision" binding:"required"`
	Windows  []WeeklyAvailabilityWindow `json:"windows" binding:"required"`
}

type WeeklyAvailabilityWindow struct {
	DayOfWeek string `json:"day_of_week" binding:"required" enums:"monday,tuesday,wednesday,thursday,friday,saturday,sunday"`
	StartTime string `json:"start_time" binding:"required"`
	EndTime   string `json:"end_time" binding:"required"`
}

type ScheduleRevisionConflict struct {
	Error     string `json:"error" binding:"required" enums:"schedule_revision_conflict"`
	Message   string `json:"message" binding:"required"`
	RequestID string `json:"request_id" binding:"required" format:"uuid"`
}

func (w *WeeklyAvailabilityWindow) UnmarshalJSON(data []byte) error {
	type windowFields WeeklyAvailabilityWindow
	return handlers.DecodeJSONObject(data, (*windowFields)(w), "day_of_week", "start_time", "end_time")
}

func NewWeeklyAvailabilityHandler(provider *Handler, weekly *services.WeeklyAvailabilityService) *WeeklyAvailabilityHandler {
	return &WeeklyAvailabilityHandler{provider: provider, weekly: weekly}
}

// GetOwnWeeklyAvailability returns the caller's week and its revision.
// @Summary Read the authenticated independent professional's weekly availability
// @Description Returns the current weekly revision and ordered UTC windows when live availability edits are enabled.
// @ID getOwnWeeklyAvailability
// @Tags ProviderAvailability
// @Produce json
// @Security BearerAuth
// @Success 200 {object} WeeklyAvailability
// @Header 200 {string} Cache-Control "no-store"
// @Failure 401 {object} handlers.ErrorResponse
// @Header 401 {string} WWW-Authenticate "Bearer"
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Failure 503 {object} handlers.ErrorResponse
// @Router /professionals/me/availability [get]
func (h *WeeklyAvailabilityHandler) GetOwnWeeklyAvailability(c *gin.Context) {
	const operation = "getOwnWeeklyAvailability"
	owner, ok := h.provider.resolveOwner(c, operation)
	if !ok {
		return
	}
	week, err := h.weekly.ReadWeekly(c.Request.Context(), owner)
	if err != nil {
		handlers.WriteStorageError(c, operation, err)
		return
	}
	writeWeeklyAvailability(c, week)
}

// ReplaceOwnWeeklyAvailability conditionally replaces the caller's UTC week.
// @Summary Replace the authenticated independent professional's weekly availability
// @Description Replaces the week when the revision matches and preserves existing appointments.
// @ID replaceOwnWeeklyAvailability
// @Tags ProviderAvailability
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param schedule body WeeklyAvailability true "Replacement weekly availability and last-read revision"
// @Success 200 {object} WeeklyAvailability
// @Header 200 {string} Cache-Control "no-store"
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Header 401 {string} WWW-Authenticate "Bearer"
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 409 {object} ScheduleRevisionConflict
// @Failure 500 {object} handlers.ErrorResponse
// @Failure 503 {object} handlers.ErrorResponse
// @Router /professionals/me/availability [put]
func (h *WeeklyAvailabilityHandler) ReplaceOwnWeeklyAvailability(c *gin.Context) {
	const operation = "replaceOwnWeeklyAvailability"
	owner, ok := h.provider.resolveOwner(c, operation)
	if !ok {
		return
	}
	var req WeeklyAvailability
	if err := handlers.DecodeJSON(c, &req, "revision", "windows"); err != nil {
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Invalid weekly availability")
		return
	}
	windows := make([]appointment.WeeklyWindow, len(req.Windows))
	for i, window := range req.Windows {
		windows[i] = appointment.WeeklyWindow(window)
	}
	ctx := c.Request.Context()
	account, _ := auth_handler.ProfessionalUserID(ctx)
	week, err := h.weekly.ReplaceWeekly(ctx, account, owner, req.Revision, windows)
	switch {
	case errors.Is(err, services.ErrInvalidWeeklyAvailability):
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Invalid weekly availability")
	case errors.Is(err, user.ErrIndependentProfileRequired):
		handlers.WriteError(c, operation, http.StatusForbidden, "forbidden", "Independent professional access required")
	case errors.Is(err, appointment.ErrScheduleRevisionConflict):
		handlers.WriteError(c, operation, http.StatusConflict, "schedule_revision_conflict", "Weekly schedule has changed")
	case err != nil:
		handlers.WriteStorageError(c, operation, err)
	default:
		writeWeeklyAvailability(c, week)
	}
}

func writeWeeklyAvailability(c *gin.Context, week appointment.WeeklySchedule) {
	windows := make([]WeeklyAvailabilityWindow, len(week.Windows))
	for i, window := range week.Windows {
		windows[i] = WeeklyAvailabilityWindow(window)
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, WeeklyAvailability{Revision: week.Revision, Windows: windows})
}
