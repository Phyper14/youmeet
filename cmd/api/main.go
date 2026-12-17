package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
	"youmeet/internal/adapters/handlers"
	"youmeet/internal/adapters/handlers/appointment_handler"
	"youmeet/internal/adapters/handlers/auth_handler"
	"youmeet/internal/adapters/handlers/provider_handler"
	"youmeet/internal/adapters/repositories"
	"youmeet/internal/core/domain/appointment"
	"youmeet/internal/core/domain/auth"
	"youmeet/internal/core/domain/service"
	"youmeet/internal/core/domain/user"
	"youmeet/internal/core/services"
	"youmeet/internal/infra/database"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Send the token returned by login as Bearer <token>.
func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	var listenerConfig net.ListenConfig
	err := run(ctx, func(ctx context.Context) (net.Listener, error) {
		return listenerConfig.Listen(ctx, "tcp", ":8080")
	})
	stop()
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("service failed", "timestamp", time.Now().UTC(), "request_id", uuid.NewString(), "error", "service_lifecycle")
		os.Exit(1)
	}
}

const liveAvailabilityEnv = "YOUMEET_LIVE_AVAILABILITY_EDITS"

func liveAvailabilityEnabled() (bool, error) {
	value, set := os.LookupEnv(liveAvailabilityEnv)
	switch {
	case !set || value == "false":
		return false, nil
	case value == "true":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be true or false", liveAvailabilityEnv)
	}
}

func run(ctx context.Context, listen func(context.Context) (net.Listener, error)) error {
	liveAvailability, err := liveAvailabilityEnabled()
	if err != nil {
		return err
	}
	startup, stopStartup := context.WithTimeout(ctx, 30*time.Second)
	defer stopStartup()
	db, err := database.NewDBClient(startup)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}

	if err := migrate(db.WithContext(startup)); err != nil {
		return errors.Join(fmt.Errorf("migrate database: %w", err), db.Close())
	}

	// Repositórios
	userRepo := repositories.NewUserRepository(db)
	appointmentRepo := repositories.NewAppointmentRepository(db)
	serviceRepo := repositories.NewServiceRepository(db)
	professionalRepo := repositories.NewProfessionalRepository(db)

	// Serviços
	authService := services.NewAuthService(userRepo, repositories.NewSessionRepository(db), time.Now)
	availabilityRepo := repositories.NewAvailabilityRepository(db)
	bookingService := services.NewBookingService(appointmentRepo, serviceRepo, professionalRepo, availabilityRepo, appointmentRepo, time.Now)

	providerService := services.NewProviderService(professionalRepo, serviceRepo)
	var weeklyAvailability *services.WeeklyAvailabilityService
	if liveAvailability {
		weeklyAvailability = services.NewWeeklyAvailabilityService(availabilityRepo)
	}

	listener, err := listen(startup)
	if err != nil {
		return errors.Join(fmt.Errorf("listen for HTTP: %w", err), db.Close())
	}
	stopStartup()
	return serveHTTP(ctx, newHTTPServer(newRouter(authService, bookingService, providerService, weeklyAvailability)), listener, db.Close)
}

func migrate(db repositories.DBClient) error {
	if err := db.AutoMigrate(
		&user.User{},
		&auth.Session{},
		&user.Company{},
		&user.Professional{},
		&appointment.Appointment{},
		&appointment.Claim{},
		&appointment.Availability{},
		&service.Service{},
	); err != nil {
		return err
	}
	return repositories.MigrateProfessionalScheduleGuardV1(db)
}

func newHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler: handler, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second,
	}
}

func serveHTTP(ctx context.Context, server *http.Server, listener net.Listener, closePool func() error) (err error) {
	defer func() { err = errors.Join(err, closePool()) }()
	result := make(chan error, 1)
	go func() { result <- server.Serve(listener) }()
	select {
	case err := <-result:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve HTTP: %w", err)
	case <-ctx.Done():
		drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		shutdownErr := server.Shutdown(drain)
		if shutdownErr != nil {
			shutdownErr = errors.Join(shutdownErr, server.Close())
		}
		serveErr := <-result
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
		return errors.Join(shutdownErr, serveErr)
	}
}

func newRouter(authService *services.AuthService, bookingService *services.BookingService, providerService *services.ProviderService, weeklyAvailability *services.WeeklyAvailabilityService) *gin.Engine {
	// Handlers
	authHandler := auth_handler.NewHandler(authService)
	appointmentHandler := appointment_handler.NewHandler(bookingService)

	r := gin.New()
	r.HandleMethodNotAllowed = true
	if err := r.SetTrustedProxies(nil); err != nil {
		panic("could not disable trusted proxies")
	}
	r.Use(gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, _ interface{}) {
		c.Abort()
		handlers.WriteError(c, "recoverRequest", http.StatusInternalServerError, "internal_error", "Unexpected server error")
	}))

	// Rotas de autenticação
	auth := r.Group("/auth")
	{
		auth.POST("/register", authHandler.Register)
		auth.POST("/login", authHandler.Login)
	}

	// Rotas de agendamentos
	r.POST("/appointments", authHandler.RequireCustomer("bookAppointment"), appointmentHandler.BookAppointment)
	r.GET("/professionals/:professionalId/services/:serviceId/availability", authHandler.RequireCustomer("listAvailableSlots"), appointmentHandler.ListAvailableSlots)
	r.GET("/appointments/:clientId", authHandler.RequireCustomer("listCustomerAppointments"), appointmentHandler.GetAppointments)

	if providerService != nil {
		providerHandler := provider_handler.NewHandler(providerService)
		r.GET("/professionals/me/services", authHandler.RequireProfessional("listOwnServices"), providerHandler.ListOwnServices)
		r.POST("/professionals/me/services", authHandler.RequireProfessional("createOwnService"), providerHandler.CreateOwnService)
		r.PUT("/professionals/me/services/:serviceId/details", authHandler.RequireProfessional("replaceOwnServiceDetails"), providerHandler.ReplaceOwnServiceDetails)
		if weeklyAvailability != nil {
			weeklyHandler := provider_handler.NewWeeklyAvailabilityHandler(providerHandler, weeklyAvailability)
			r.GET("/professionals/me/availability", authHandler.RequireProfessional("getOwnWeeklyAvailability"), weeklyHandler.GetOwnWeeklyAvailability)
			r.PUT("/professionals/me/availability", authHandler.RequireProfessional("replaceOwnWeeklyAvailability"), weeklyHandler.ReplaceOwnWeeklyAvailability)
		}
	}

	r.GET("/health-check/liveness", getLiveness)
	r.GET("/health-check/readiness", getReadiness)
	routes := r.Routes()
	r.NoMethod(func(c *gin.Context) {
		c.Header("Allow", allowedMethods(routes, c.Request.URL.Path))
	})
	return r
}

// Gin 1.9 detects unsupported methods but leaves the Allow header to the application.
func allowedMethods(routes gin.RoutesInfo, path string) string {
	requestParts := strings.Split(path, "/")
	var methods []string
	for _, route := range routes {
		routeParts := strings.Split(route.Path, "/")
		if slices.EqualFunc(routeParts, requestParts, func(pattern, segment string) bool {
			return pattern == segment || strings.HasPrefix(pattern, ":") && segment != ""
		}) {
			methods = append(methods, route.Method)
		}
	}
	slices.Sort(methods)
	return strings.Join(slices.Compact(methods), ", ")
}

type ProbeResponse struct {
	Status string `json:"status"`
}

// getLiveness reports process liveness.
// @Summary Return the current process liveness status
// @ID getLiveness
// @Tags Health
// @Produce json
// @Success 200 {object} ProbeResponse
// @Router /health-check/liveness [get]
func getLiveness(c *gin.Context) {
	c.JSON(http.StatusOK, ProbeResponse{Status: "alive"})
}

// getReadiness reports process readiness.
// @Summary Return the current process readiness status
// @ID getReadiness
// @Tags Health
// @Produce json
// @Success 200 {object} ProbeResponse
// @Router /health-check/readiness [get]
func getReadiness(c *gin.Context) {
	c.JSON(http.StatusOK, ProbeResponse{Status: "ready"})
}
