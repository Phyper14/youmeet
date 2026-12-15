package appointment_handler

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"youmeet/internal/adapters/handlers"
	"youmeet/internal/adapters/handlers/auth_handler"
	"youmeet/internal/core/domain/appointment"
	"youmeet/internal/core/domain/service"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"youmeet/internal/core/services"
)

type Handler struct {
	bookingService *services.BookingService
}

func NewHandler(bookingService *services.BookingService) *Handler {
	return &Handler{
		bookingService: bookingService,
	}
}

// BookAppointment commits a slot for the authenticated customer.
// @Summary Book a slot for the authenticated customer
// @ID bookAppointment
// @Tags Appointments
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param booking body BookAppointmentRequest true "Professional, service and UTC slot"
// @Success 201 {object} appointment.Appointment
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Header 401 {string} WWW-Authenticate "Bearer"
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Failure 409 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Failure 503 {object} handlers.ErrorResponse
// @Router /appointments [post]
func (h *Handler) BookAppointment(c *gin.Context) {
	const operation = "bookAppointment"
	ctx := c.Request.Context()
	customerID, ok := auth_handler.CustomerID(ctx)
	if !ok {
		handlers.WriteError(c, operation, http.StatusForbidden, "forbidden", "Customer access required")
		return
	}
	var req BookAppointmentRequest
	if err := handlers.DecodeJSON(c, &req, "professional_id", "service_id", "start_time"); err != nil {
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Invalid booking")
		return
	}

	professionalID, validProfessional := pathID(req.ProfessionalID)
	serviceID, validService := pathID(req.ServiceID)
	const utcLayout = "2006-01-02T15:04:00Z"
	start, err := time.Parse(utcLayout, req.StartTime)
	if !validProfessional || !validService || err != nil || start.Format(utcLayout) != req.StartTime || !services.IsBookingGridStart(start) {
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Invalid booking")
		return
	}

	booked, err := h.bookingService.BookAppointment(ctx, services.BookAppointmentInput{
		ClientID:       customerID,
		ProfessionalID: professionalID,
		ServiceID:      serviceID,
		Start:          start,
	})
	switch {
	case errors.Is(err, services.ErrBookingDateRange):
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Date outside booking horizon")
	case errors.Is(err, service.ErrOfferingNotFound):
		handlers.WriteError(c, operation, http.StatusNotFound, "offering_not_found", "Offering not found")
	case errors.Is(err, appointment.ErrSlotUnavailable):
		handlers.WriteError(c, operation, http.StatusConflict, "slot_unavailable", "Slot unavailable")
	case err != nil:
		handlers.WriteStorageError(c, operation, err)
	default:
		c.JSON(http.StatusCreated, booked)
	}
}

// GetAppointments returns the authenticated customer's bookings.
// @Summary List the authenticated customer's appointments
// @ID listCustomerAppointments
// @Tags Appointments
// @Produce json
// @Security BearerAuth
// @Param clientId path string true "Customer UUID" format(uuid)
// @Success 200 {array} appointment.Appointment
// @Header 200 {string} Cache-Control "no-store"
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Header 401 {string} WWW-Authenticate "Bearer"
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Failure 503 {object} handlers.ErrorResponse
// @Router /appointments/{clientId} [get]
func (h *Handler) GetAppointments(c *gin.Context) {
	const operation = "listCustomerAppointments"
	clientID, ok := pathID(c.Param("clientId"))
	if !ok {
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Invalid customer ID")
		return
	}
	customerID, ok := auth_handler.CustomerID(c.Request.Context())
	if !ok || customerID != clientID {
		handlers.WriteError(c, operation, http.StatusForbidden, "forbidden", "Customer access required")
		return
	}

	appointments, err := h.bookingService.GetAppointments(c.Request.Context(), customerID)
	if err != nil {
		handlers.WriteStorageError(c, operation, err)
		return
	}

	if appointments == nil {
		appointments = []*appointment.Appointment{}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, appointments)
}

type AvailableSlotsResponse struct {
	ProfessionalID  uuid.UUID   `json:"professional_id"`
	ServiceID       uuid.UUID   `json:"service_id"`
	Date            string      `json:"date"`
	DurationMinutes int         `json:"duration_minutes"`
	StartTimes      []time.Time `json:"start_times"`
}

// ListAvailableSlots returns the open times for a configured service.
// @Summary List available starts on one UTC date for an independent professional's service
// @ID listAvailableSlots
// @Tags Appointments
// @Produce json
// @Security BearerAuth
// @Param professionalId path string true "Professional UUID" format(uuid)
// @Param serviceId path string true "Service UUID" format(uuid)
// @Param date query string true "UTC calendar date" format(date)
// @Success 200 {object} AvailableSlotsResponse
// @Header 200 {string} Cache-Control "no-store"
// @Failure 400 {object} handlers.ErrorResponse
// @Failure 401 {object} handlers.ErrorResponse
// @Header 401 {string} WWW-Authenticate "Bearer"
// @Failure 403 {object} handlers.ErrorResponse
// @Failure 404 {object} handlers.ErrorResponse
// @Failure 500 {object} handlers.ErrorResponse
// @Failure 503 {object} handlers.ErrorResponse
// @Router /professionals/{professionalId}/services/{serviceId}/availability [get]
func (h *Handler) ListAvailableSlots(c *gin.Context) {
	const operation = "listAvailableSlots"
	professionalID, validProfessional := pathID(c.Param("professionalId"))
	serviceID, validService := pathID(c.Param("serviceId"))
	dates, _ := c.GetQueryArray("date")
	if !validProfessional || !validService || len(dates) != 1 {
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Invalid offering or date")
		return
	}
	date, err := time.Parse(time.DateOnly, dates[0])
	if err != nil || date.Format(time.DateOnly) != dates[0] {
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Invalid date")
		return
	}
	slots, err := h.bookingService.ListAvailableSlots(c.Request.Context(), professionalID, serviceID, date)
	switch {
	case errors.Is(err, services.ErrBookingDateRange):
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Date outside booking horizon")
	case errors.Is(err, service.ErrOfferingNotFound):
		handlers.WriteError(c, operation, http.StatusNotFound, "offering_not_found", "Offering not found")
	case err != nil:
		handlers.WriteStorageError(c, operation, err)
	default:
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, AvailableSlotsResponse{
			ProfessionalID: slots.ProfessionalID, ServiceID: slots.ServiceID,
			Date: slots.Date.Format(time.DateOnly), DurationMinutes: slots.DurationMinutes, StartTimes: slots.StartTimes,
		})
	}
}

func pathID(raw string) (uuid.UUID, bool) {
	id, err := uuid.Parse(raw)
	return id, err == nil && id != uuid.Nil && strings.EqualFold(raw, id.String())
}
