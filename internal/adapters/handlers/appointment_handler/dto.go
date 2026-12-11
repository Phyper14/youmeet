package appointment_handler

type BookAppointmentRequest struct {
	ProfessionalID string `json:"professional_id" binding:"required" format:"uuid"`
	ServiceID      string `json:"service_id" binding:"required" format:"uuid"`
	StartTime      string `json:"start_time" binding:"required" format:"date-time"`
}
