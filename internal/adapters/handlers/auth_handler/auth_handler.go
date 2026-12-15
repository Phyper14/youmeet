package auth_handler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"youmeet/internal/adapters/handlers"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"youmeet/internal/core/domain/auth"
	"youmeet/internal/core/services"
)

type Handler struct {
	authService *services.AuthService
}

func NewHandler(authService *services.AuthService) *Handler {
	return &Handler{
		authService: authService,
	}
}

// Register creates a customer, company or professional account.
// @Summary Register a user
// @ID registerUser
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body RegisterRequest true "Registration"
// @Success 201 {object} RegisterResponse
// @Failure 400 {object} LegacyError
// @Failure 500,503 {object} handlers.ErrorResponse
// @Router /auth/register [post]
func (h *Handler) Register(c *gin.Context) {
	var req RegisterRequest
	if err := handlers.DecodeJSON(c, &req, "name", "email", "password", "role"); err != nil || len(req.Password) > 72 {
		c.JSON(http.StatusBadRequest, LegacyError{Error: "Dados de registro inválidos"})
		return
	}

	authReq := &auth.RegisterRequest{
		Name:     req.Name,
		Email:    req.Email,
		Password: req.Password,
		Role:     req.Role,
	}

	account, err := h.authService.Register(c.Request.Context(), authReq)
	switch {
	case errors.Is(err, auth.ErrDuplicateAccount):
		c.JSON(http.StatusBadRequest, LegacyError{Error: "Usuário já existe"})
	case errors.Is(err, auth.ErrInvalidRole):
		c.JSON(http.StatusBadRequest, LegacyError{Error: "Dados de registro inválidos"})
	case err != nil:
		handlers.WriteStorageError(c, "registerUser", err)
	default:
		c.JSON(http.StatusCreated, RegisterResponse{
			Message: "Usuário criado com sucesso",
			User:    UserResponse{ID: account.ID.String(), Name: account.Name, Email: account.Email, Role: account.Role},
		})
	}
}

type UserResponse struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
	Role  string `json:"role"`
}

type RegisterResponse struct {
	Message string       `json:"message"`
	User    UserResponse `json:"user"`
}

type LegacyError struct {
	Error string `json:"error"`
}

type LoginResponse struct {
	Token string       `json:"token"`
	User  UserResponse `json:"user"`
}

// Login issues the account's current bearer token.
// @Summary Sign in and obtain a bearer session token
// @ID createSession
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body LoginRequest true "Credentials"
// @Success 200 {object} LoginResponse
// @Header 200 {string} Cache-Control "no-store"
// @Failure 400,401,500,503 {object} handlers.ErrorResponse
// @Router /auth/login [post]
func (h *Handler) Login(c *gin.Context) {
	const operation = "createSession"
	var req LoginRequest
	if err := handlers.DecodeJSON(c, &req, "email", "password"); err != nil || len(req.Password) > 72 {
		handlers.WriteError(c, operation, http.StatusBadRequest, "invalid_request", "Invalid login request")
		return
	}
	response, err := h.authService.Login(c.Request.Context(), &auth.AuthRequest{Email: req.Email, Password: req.Password})
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		handlers.WriteError(c, operation, http.StatusUnauthorized, "unauthorized", "Invalid credentials")
	case err != nil:
		handlers.WriteStorageError(c, operation, err)
	default:
		c.Header("Cache-Control", "no-store")
		account := response.User
		c.JSON(http.StatusOK, LoginResponse{
			Token: response.Token,
			User:  UserResponse{ID: account.ID.String(), Name: account.Name, Email: account.Email, Role: account.Role},
		})
	}
}

type accountContextKey uint8

const (
	customerContextKey accountContextKey = iota
	professionalContextKey
)

func CustomerID(ctx context.Context) (uuid.UUID, bool) {
	id, ok := ctx.Value(customerContextKey).(uuid.UUID)
	return id, ok
}

func ProfessionalUserID(ctx context.Context) (uuid.UUID, bool) {
	id, ok := ctx.Value(professionalContextKey).(uuid.UUID)
	return id, ok
}

func (h *Handler) RequireCustomer(operation string) gin.HandlerFunc {
	return h.requireRole(operation, "client", "Customer access required", customerContextKey)
}

func (h *Handler) RequireProfessional(operation string) gin.HandlerFunc {
	return h.requireRole(operation, "professional", "Independent professional access required", professionalContextKey)
}

func (h *Handler) requireRole(operation, role, forbiddenMessage string, key accountContextKey) gin.HandlerFunc {
	return func(c *gin.Context) {
		headers := c.Request.Header.Values("Authorization")
		if len(headers) != 1 {
			rejectSession(c, operation)
			return
		}
		scheme, token, found := strings.Cut(headers[0], " ")
		if !found || !strings.EqualFold(scheme, "Bearer") || len(token) != 43 {
			rejectSession(c, operation)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		account, err := h.authService.ValidateToken(ctx, token)
		if errors.Is(err, auth.ErrInvalidSession) {
			rejectSession(c, operation)
			return
		}
		if err != nil {
			c.Abort()
			handlers.WriteStorageError(c, operation, err)
			return
		}
		if account.Role != role {
			c.Abort()
			handlers.WriteError(c, operation, http.StatusForbidden, "forbidden", forbiddenMessage)
			return
		}
		c.Request = c.Request.WithContext(context.WithValue(ctx, key, account.ID))
		c.Next()
	}
}

func rejectSession(c *gin.Context, operation string) {
	c.Abort()
	c.Header("WWW-Authenticate", "Bearer")
	handlers.WriteError(c, operation, http.StatusUnauthorized, "unauthorized", "Valid bearer session required")
}
