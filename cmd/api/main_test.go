// main_test.go
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"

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
)

const registrationPassword = "chosen-passphrase"

func accountTestDB(t *testing.T) repositories.DBClient {
	t.Helper()
	db, err := database.NewSQLiteClient(t.Context(), filepath.Join(t.TempDir(), "youmeet.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := db.AutoMigrate(&user.User{}, &user.Company{}, &user.Professional{}, &auth.Session{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func accountTestRouter(db repositories.DBClient) *gin.Engine {
	authService := services.NewAuthService(repositories.NewUserRepository(db), repositories.NewSessionRepository(db), time.Now)
	bookingService := testBookingService(db, time.Now)
	return newRouter(authService, bookingService, nil, nil)
}

func callRoute(router http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	return response
}

func registerTestAccount(t *testing.T, router http.Handler, email, role string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(auth_handler.RegisterRequest{Name: "Fixture", Email: email, Password: registrationPassword, Role: role})
	if err != nil {
		t.Error(err)
		return httptest.NewRecorder()
	}
	return callRoute(router, http.MethodPost, "/auth/register", string(body))
}

// The session work must preserve onboarding for all supported roles.
func TestRouter_RegistersAllExistingRoles(t *testing.T) {
	db := accountTestDB(t)
	router := accountTestRouter(db)
	tests := []struct{ role, email string }{
		{"client", "josé@example.test"},
		{"company", "company@example.test"},
		{"professional", "professional@example.test"},
	}
	for _, tt := range tests {
		t.Run(tt.role, func(t *testing.T) {
			response := registerTestAccount(t, router, tt.email, tt.role)
			var created auth_handler.RegisterResponse
			if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusCreated || created.Message == "" ||
				created.User.Name != "Fixture" || created.User.Role != tt.role || created.User.Email != tt.email || strings.Contains(response.Body.String(), "password") {
				t.Fatalf("registration returned %d, %s", response.Code, response.Body.String())
			}
			var account user.User
			if err := db.First(&account, "email = ?", tt.email); err != nil {
				t.Fatal(err)
			}
			cost, err := bcrypt.Cost([]byte(account.PasswordHash))
			if err != nil || cost != 12 || account.ID.String() != created.User.ID {
				t.Fatalf("persisted account differs or hash cost = %d: %v", cost, err)
			}
			switch tt.role {
			case "company":
				var company user.Company
				if err := db.First(&company, "user_id = ?", account.ID); err != nil || company.Name != account.Name {
					t.Fatalf("company profile missing: %v", err)
				}
			case "professional":
				var professional user.Professional
				if err := db.First(&professional, "user_id = ?", account.ID); err != nil ||
					professional.Name != account.Name || professional.CompanyID != nil {
					t.Fatalf("independent professional profile missing: %v", err)
				}
			}
		})
	}
	login := callRoute(router, http.MethodPost, "/auth/login", `{"email":"josé@example.test","password":"chosen-passphrase"}`)
	if login.Code != http.StatusOK {
		t.Fatalf("internationalized client login returned %d: %s", login.Code, login.Body)
	}
}

type registrationDB struct {
	repositories.DBClient
	beforeInsert func()
	findError    error
	insertError  error
	profileError error
}

func (db registrationDB) WithContext(ctx context.Context) repositories.DBClient {
	db.DBClient = db.DBClient.WithContext(ctx)
	return db
}

func (db registrationDB) First(dest interface{}, conditions ...interface{}) error {
	if db.findError != nil {
		return db.findError
	}
	return db.DBClient.First(dest, conditions...)
}

func (db registrationDB) Transaction(ctx context.Context, run func(repositories.DBClient) error) error {
	return db.DBClient.Transaction(ctx, func(tx repositories.DBClient) error {
		db.DBClient = tx
		return run(db)
	})
}

func (db registrationDB) InsertOnConflict(value interface{}, keys, updates []string) (int64, error) {
	if db.beforeInsert != nil {
		db.beforeInsert()
	}
	if db.insertError != nil {
		return 0, db.insertError
	}
	return db.DBClient.InsertOnConflict(value, keys, updates)
}

func (db registrationDB) Create(value interface{}) error {
	if _, isProfile := value.(*user.Professional); isProfile && db.profileError != nil {
		return db.profileError
	}
	return db.DBClient.Create(value)
}

// Duplicate accounts and rejected profiles have different HTTP and persistence outcomes.
func TestRouter_RejectsDuplicateRegistrationAndSanitizesFailures(t *testing.T) {
	db := accountTestDB(t)
	router := accountTestRouter(db)
	awaitingInsert := make(chan struct{}, 2)
	proceed := make(chan struct{})
	racing := accountTestRouter(registrationDB{DBClient: db, beforeInsert: func() {
		awaitingInsert <- struct{}{}
		<-proceed
	}})
	const email = "race@example.test"
	results := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			results <- registerTestAccount(t, racing, email, "client").Code
		}()
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for i := 0; i < 2; i++ {
		select {
		case <-awaitingInsert:
		case <-timer.C:
			close(proceed)
			t.Fatal("both requests must reach the insert barrier")
		}
	}
	close(proceed)
	first, second := <-results, <-results
	if first > second {
		first, second = second, first
	}
	if first != http.StatusCreated || second != http.StatusBadRequest {
		t.Fatalf("same email inserts returned %d and %d", first, second)
	}
	duplicate := registerTestAccount(t, router, email, "client")
	const validFields = `"name":"Fixture","email":"rejected@example.test","password":"chosen-passphrase","role":"client"`
	for _, response := range []*httptest.ResponseRecorder{
		duplicate,
		callRoute(router, http.MethodPost, "/auth/register", "{"),
		callRoute(router, http.MethodPost, "/auth/register", "{"+validFields+`,"role":"client"}`),
		callRoute(router, http.MethodPost, "/auth/register", "{"+validFields+`,"other":true}`),
		callRoute(router, http.MethodPost, "/auth/register", "{"+validFields+"}{}"),
	} {
		var body map[string]string
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil ||
			response.Code != http.StatusBadRequest || len(body) != 1 || body["error"] == "" {
			t.Fatalf("invalid legacy response: %d %s", response.Code, response.Body)
		}
	}
	for _, tt := range []struct {
		db     registrationDB
		status int
	}{
		{registrationDB{DBClient: db, findError: context.DeadlineExceeded}, http.StatusServiceUnavailable},
		{registrationDB{DBClient: db, insertError: context.DeadlineExceeded}, http.StatusServiceUnavailable},
		{registrationDB{DBClient: db, profileError: errors.New("raw SQL fixture secret")}, http.StatusInternalServerError},
	} {
		response := registerTestAccount(t, accountTestRouter(tt.db), "fail@example.test", "professional")
		var body handlers.ErrorResponse
		decodeErr := json.Unmarshal(response.Body.Bytes(), &body)
		_, idErr := uuid.Parse(body.RequestID)
		if decodeErr != nil || response.Code != tt.status ||
			idErr != nil || strings.Contains(response.Body.String(), "fixture secret") {
			t.Fatalf("unsafe or invalid storage response: %d %s", response.Code, response.Body)
		}
	}
	var users []user.User
	if err := db.Find(&users); err != nil || len(users) != 1 || users[0].Email != email {
		t.Fatalf("expected only the winning account, got %d rows: %v", len(users), err)
	}
	var profiles []user.Professional
	if err := db.Find(&profiles); err != nil || len(profiles) != 0 {
		t.Fatalf("unexpected persisted profiles: %d, %v", len(profiles), err)
	}
}

// Deployment probes must keep their successful status and response bodies.
func TestRouter_PreservesHealthResponses(t *testing.T) {
	router := accountTestRouter(accountTestDB(t))
	for path, want := range map[string]string{"liveness": `{"status":"alive"}`, "readiness": `{"status":"ready"}`} {
		t.Run(path, func(t *testing.T) {
			response := callRoute(router, http.MethodGet, "/health-check/"+path, "")
			if response.Code != http.StatusOK || response.Body.String() != want {
				t.Fatalf("probe returned %d, %s", response.Code, response.Body)
			}
		})
	}
	for path, allow := range map[string]string{
		"/health-check/readiness": http.MethodGet,
		"/auth/login":             http.MethodPost,
		"/appointments":           http.MethodPost,
		"/appointments/18a0f5ab-0df6-4d12-8080-d0e39b1d53d7": http.MethodGet,
	} {
		response := callRoute(router, http.MethodOptions, path, "")
		if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != allow {
			t.Errorf("unsupported method for %s returned %d with Allow %q, want 405 with Allow %q",
				path, response.Code, response.Header().Get("Allow"), allow)
		}
	}
	unknown := callRoute(router, http.MethodOptions, "/health-check/unknown", "")
	if unknown.Code != http.StatusNotFound || unknown.Header().Get("Allow") != "" {
		t.Errorf("unknown path returned %d with Allow %q, want 404 without Allow", unknown.Code, unknown.Header().Get("Allow"))
	}
}

// A token returned by sign-in must authenticate after service recreation.
func TestRouter_LoginIssuesDurableSession(t *testing.T) {
	db := accountTestDB(t)
	router := accountTestRouter(db)
	const email = "durable@example.test"
	registration := registerTestAccount(t, router, email, "client")
	if registration.Code != http.StatusCreated {
		t.Fatalf("expected customer registration; got %d: %s", registration.Code, registration.Body)
	}
	now := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	accountRepo := repositories.NewUserRepository(db)
	sessionRepo := repositories.NewSessionRepository(db)
	firstService := services.NewAuthService(accountRepo, sessionRepo, func() time.Time { return now })
	loginRouter := newRouter(firstService, nil, nil, nil)
	request := `{"email":"durable@example.test","password":"` + registrationPassword + `"}`
	response := callRoute(loginRouter, http.MethodPost, "/auth/login", request)
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 200 and no-store; got %d and %q", response.Code, response.Header().Get("Cache-Control"))
	}
	var result auth_handler.LoginResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.User.Email != email ||
		result.User.ID == "" || result.User.Name != "Fixture" || result.User.Role != "client" {
		t.Fatalf("expected registered user in login response; got %+v (%v)", result.User, err)
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(result.Token)
	if err != nil || len(secret) != 32 {
		t.Fatalf("expected a canonical 32-byte session token, got decoded length %d (%v)", len(secret), err)
	}
	digest := sha256.Sum256(secret)
	var stored auth.Session
	if err := db.First(&stored, "user_id = ?", result.User.ID); err != nil {
		t.Fatal(err)
	}
	if stored.TokenDigest != hex.EncodeToString(digest[:]) || stored.TokenDigest == result.Token ||
		!stored.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatal("expected persisted SHA-256 digest and one-hour expiry")
	}
	recreated := services.NewAuthService(repositories.NewUserRepository(db), repositories.NewSessionRepository(db), func() time.Time { return now })
	authenticated, err := recreated.ValidateToken(context.Background(), result.Token)
	if err != nil || authenticated.ID.String() != result.User.ID {
		t.Fatalf("expected persisted session to authenticate across service recreation: %v", err)
	}
	const legacyEmail = "legacy@example.test"
	hash, err := bcrypt.GenerateFromPassword([]byte(registrationPassword), 10)
	if err != nil {
		t.Fatal(err)
	}
	legacy := auth.NewAccount{User: user.User{
		ID: uuid.New(), Name: "Legacy account", Email: legacyEmail, PasswordHash: string(hash), Role: "client",
	}}
	if err := accountRepo.CreateAccount(context.Background(), legacy); err != nil {
		t.Fatal(err)
	}
	legacyRequest := strings.Replace(request, email, legacyEmail, 1)
	legacyLogin := callRoute(loginRouter, http.MethodPost, "/auth/login", legacyRequest)
	if legacyLogin.Code != http.StatusOK {
		t.Fatalf("expected a cost-10 account to sign in; got %d", legacyLogin.Code)
	}
}

// Validate transport boundaries and keep raw backend details out of responses and logs.
func TestRouter_ValidatesLoginAndRedactsFailures(t *testing.T) {
	db := accountTestDB(t)
	const email = "private@example.test"
	password := strings.Repeat("é", 36)
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	account := auth.NewAccount{User: user.User{
		ID: uuid.New(), Name: "Private fixture", Email: email, PasswordHash: string(hash), Role: "client",
	}}
	if err := repositories.NewUserRepository(db).CreateAccount(context.Background(), account); err != nil {
		t.Fatal(err)
	}
	valid := `{"email":"` + email + `","password":"` + password + `"}`
	const bodyLimit = 4096
	atLimit := valid + strings.Repeat(" ", bodyLimit-len(valid))
	router := accountTestRouter(db)
	const privateSQL = "SELECT secret FROM sessions"
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })
	tests := []struct {
		name   string
		body   string
		err    error
		status int
		code   string
	}{
		{"72 password bytes", valid, nil, http.StatusOK, ""},
		{"73 password bytes", strings.Replace(valid, password, password+"a", 1), nil, http.StatusBadRequest, "invalid_request"},
		{"body at 4096", atLimit, nil, http.StatusOK, ""},
		{"body at 4097", atLimit + " ", nil, http.StatusBadRequest, "invalid_request"},
		{"wrong password", strings.Replace(valid, password, "wrong-password", 1), nil, http.StatusUnauthorized, "unauthorized"},
		{"invalid email", strings.Replace(valid, email, "bad-address", 1), nil, http.StatusBadRequest, "invalid_request"},
		{"duplicate field", strings.Replace(valid, "{", `{"email":"duplicate@example.test",`, 1), nil, http.StatusBadRequest, "invalid_request"},
		{"unknown field", strings.Replace(valid, "{", `{"extra":true,`, 1), nil, http.StatusBadRequest, "invalid_request"},
		{"trailing JSON", valid + `{}`, nil, http.StatusBadRequest, "invalid_request"},
		{"temporary storage", valid, context.DeadlineExceeded, http.StatusServiceUnavailable, "unavailable"},
		{"unexpected storage", valid, errors.New(privateSQL + "; " + email + "; " + password), http.StatusInternalServerError, "internal_error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs.Reset()
			current := router
			if tt.err != nil {
				current = accountTestRouter(registrationDB{DBClient: db, insertError: tt.err})
			}
			response := callRoute(current, http.MethodPost, "/auth/login", tt.body)
			if response.Code != tt.status {
				t.Fatalf("expected HTTP %d; got %d: %s", tt.status, response.Code, response.Body)
			}
			if tt.status == http.StatusOK {
				return
			}
			var failure handlers.ErrorResponse
			if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil || failure.Error != tt.code || failure.Message == "" {
				t.Fatalf("expected typed %q error; got %+v (%v)", tt.code, failure, err)
			}
			if id, err := uuid.Parse(failure.RequestID); err != nil || id == uuid.Nil {
				t.Fatalf("expected a UUID request identifier, got %q", failure.RequestID)
			}
			for _, sensitive := range []string{privateSQL, email, password, "wrong-password"} {
				if strings.Contains(response.Body.String(), sensitive) || strings.Contains(logs.String(), sensitive) {
					t.Fatal("expected errors and logs to redact sensitive data")
				}
			}
			if tt.status >= 500 && (!strings.Contains(logs.String(), failure.RequestID) || strings.Count(logs.String(), "request failed") != 1) {
				t.Fatalf("expected one error log correlated by request ID, got %s", logs.String())
			}
		})
	}
}

func customerTestRouter(accountDB, sessionDB, bookingDB repositories.DBClient, now func() time.Time) *gin.Engine {
	authService := services.NewAuthService(repositories.NewUserRepository(accountDB), repositories.NewSessionRepository(sessionDB), now)
	bookingService := testBookingService(bookingDB, now)
	return newRouter(authService, bookingService, nil, nil)
}

func callCustomerList(router http.Handler, clientID uuid.UUID, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/appointments/"+clientID.String(), nil)
	for _, header := range headers {
		req.Header.Add("Authorization", header)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	return response
}

func loginCustomerFixture(t *testing.T, router http.Handler, email string) string {
	t.Helper()
	result := callRoute(router, http.MethodPost, "/auth/login", `{"email":"`+email+`","password":"`+registrationPassword+`"}`)
	var login auth_handler.LoginResponse
	if err := json.Unmarshal(result.Body.Bytes(), &login); err != nil || result.Code != http.StatusOK || login.Token == "" {
		t.Fatalf("expected fixture login, got HTTP %d: %v", result.Code, err)
	}
	return login.Token
}

func createCustomerFixture(t *testing.T, db repositories.DBClient, email, role string) uuid.UUID {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(registrationPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	account := user.User{ID: uuid.New(), Name: "Fixture", Email: email, Role: role, PasswordHash: string(hash)}
	if err := repositories.NewUserRepository(db).CreateAccount(context.Background(), auth.NewAccount{User: account}); err != nil {
		t.Fatal(err)
	}
	return account.ID
}

func requireCustomerError(t *testing.T, response *httptest.ResponseRecorder, status int, code, challenge string) handlers.ErrorResponse {
	t.Helper()
	var failure handlers.ErrorResponse
	if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil || response.Code != status ||
		failure.Error != code || failure.Message == "" || response.Header().Get("WWW-Authenticate") != challenge {
		t.Fatalf("expected HTTP %d %s and challenge %q, got %d %s with %q (%v)", status, code, challenge,
			response.Code, response.Body, response.Header().Get("WWW-Authenticate"), err)
	}
	if id, err := uuid.Parse(failure.RequestID); err != nil || id == uuid.Nil {
		t.Fatal("expected a request identifier")
	}
	return failure
}

// Expired, replaced, and malformed credentials must never open a customer list.
func TestRouter_RejectsUnusableSessions(t *testing.T) {
	db := accountTestDB(t)
	if err := db.AutoMigrate(&appointment.Appointment{}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	router := customerTestRouter(db, db, db, func() time.Time { return now })
	const email = "expiry@example.test"
	customer := createCustomerFixture(t, db, email, "client")
	old := loginCustomerFixture(t, router, email)
	current := loginCustomerFixture(t, router, email)
	unknown := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	tests := []struct {
		name    string
		headers []string
	}{
		{"absent", nil},
		{"legacy", []string{"Bearer " + uuid.NewString()}},
		{"malformed", []string{"Bearer " + strings.Repeat("+", 43)}},
		{"extra separator", []string{"Bearer  " + current}},
		{"unknown", []string{"Bearer " + unknown}},
		{"duplicate", []string{"Bearer " + current, "Bearer " + current}},
		{"replaced", []string{"Bearer " + old}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requireCustomerError(t, callCustomerList(router, customer, tt.headers...), http.StatusUnauthorized, "unauthorized", "Bearer")
		})
	}
	now = now.Add(time.Hour - time.Nanosecond)
	if got := callCustomerList(router, customer, "bEaReR "+current); got.Code != http.StatusOK {
		t.Fatalf("expected current token just before expiration, got %d: %s", got.Code, got.Body)
	}
	now = now.Add(time.Nanosecond)
	requireCustomerError(t, callCustomerList(router, customer, "Bearer "+current), http.StatusUnauthorized, "unauthorized", "Bearer")
}

// Role and account boundaries prevent a customer from reading someone else’s records.
func TestRouter_ProtectsCustomerList(t *testing.T) {
	db := accountTestDB(t)
	if err := db.AutoMigrate(&appointment.Appointment{}); err != nil {
		t.Fatal(err)
	}
	router := accountTestRouter(db)
	customer := createCustomerFixture(t, db, "owner@example.test", "client")
	other := createCustomerFixture(t, db, "other@example.test", "client")
	professional := createCustomerFixture(t, db, "professional@example.test", "professional")
	customerToken := loginCustomerFixture(t, router, "owner@example.test")
	otherToken := loginCustomerFixture(t, router, "other@example.test")
	professionalToken := loginCustomerFixture(t, router, "professional@example.test")
	start := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	booking := appointment.Appointment{ID: uuid.New(), ClientID: customer, ServiceID: uuid.New(), ProfessionalID: professional,
		StartTime: start, EndTime: start.Add(time.Hour), Status: "scheduled", CreatedAt: start}
	if err := db.Create(&booking); err != nil {
		t.Fatal(err)
	}
	mine := callCustomerList(router, customer, "Bearer "+customerToken)
	var bookings []appointment.Appointment
	if err := json.Unmarshal(mine.Body.Bytes(), &bookings); err != nil || mine.Code != http.StatusOK ||
		mine.Header().Get("Cache-Control") != "no-store" || len(bookings) != 1 || bookings[0] != booking {
		t.Fatalf("expected the existing owned booking and no-store, got HTTP %d: %s (%v)", mine.Code, mine.Body, err)
	}
	empty := callCustomerList(router, other, "Bearer "+otherToken)
	if empty.Code != http.StatusOK || strings.TrimSpace(empty.Body.String()) != "[]" {
		t.Fatalf("expected an empty array for other customer, got HTTP %d: %s", empty.Code, empty.Body)
	}
	cross := callCustomerList(router, customer, "Bearer "+otherToken)
	requireCustomerError(t, cross, http.StatusForbidden, "forbidden", "")
	if strings.Contains(cross.Body.String(), booking.ID.String()) {
		t.Fatal("cross-customer request leaked the booking")
	}
	requireCustomerError(t, callCustomerList(router, professional, "Bearer "+professionalToken), http.StatusForbidden, "forbidden", "")
	requireCustomerError(t, callCustomerList(router, customer), http.StatusUnauthorized, "unauthorized", "Bearer")
	requireCustomerError(t, callCustomerList(router, uuid.Nil, "Bearer "+customerToken), http.StatusBadRequest, "invalid_request", "")
}

// Missing records and temporary or unexpected storage failures have different HTTP responses.
func TestRouter_DistinguishesIdentityFromStorageErrors(t *testing.T) {
	db := accountTestDB(t)
	const email = "storage-owner@example.test"
	customer := createCustomerFixture(t, db, email, "client")
	body := `{"email":"` + email + `","password":"` + registrationPassword + `"}`
	router := accountTestRouter(db)
	token := loginCustomerFixture(t, router, email)
	const missing = `{"email":"missing@example.test","password":"chosen-passphrase"}`
	requireCustomerError(t, callRoute(router, http.MethodPost, "/auth/login", missing), http.StatusUnauthorized, "unauthorized", "")
	unknown := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{12}, 32))
	requireCustomerError(t, callCustomerList(router, customer, "Bearer "+unknown), http.StatusUnauthorized, "unauthorized", "Bearer")
	fixtures := []struct {
		name, code string
		failure    error
		status     int
	}{
		{"transient", "unavailable", context.DeadlineExceeded, http.StatusServiceUnavailable},
		{"unexpected", "internal_error", errors.New("underlying storage detail"), http.StatusInternalServerError},
	}
	for _, tt := range fixtures {
		t.Run(tt.name, func(t *testing.T) {
			broken := registrationDB{DBClient: db, findError: tt.failure}
			accountBroken := customerTestRouter(broken, db, db, time.Now)
			sessionBroken := customerTestRouter(db, broken, db, time.Now)
			requireCustomerError(t, callRoute(accountBroken, http.MethodPost, "/auth/login", body), tt.status, tt.code, "")
			requireCustomerError(t, callCustomerList(accountBroken, customer, "Bearer "+token), tt.status, tt.code, "")
			requireCustomerError(t, callCustomerList(sessionBroken, customer, "Bearer "+token), tt.status, tt.code, "")
		})
	}
	if err := db.Delete(&user.User{}, "id = ?", customer); err != nil {
		t.Fatal(err)
	}
	requireCustomerError(t, callCustomerList(router, customer, "Bearer "+token), http.StatusUnauthorized, "unauthorized", "Bearer")
}

type observedListener struct {
	net.Listener
	closed chan struct{}
}

func (listener observedListener) Close() error {
	err := listener.Listener.Close()
	close(listener.closed)
	return err
}

// Shutdown protects resources without interrupting an active request.
func TestHTTPServer_BoundsAndDrainsRequests(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	reached := make(chan struct{})
	release := make(chan struct{})
	pool := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		close(reached)
		<-release
		select {
		case <-pool:
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	server := newHTTPServer(handler)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	finished := make(chan error, 1)
	go func() {
		finished <- serveHTTP(ctx, server, observedListener{Listener: listener, closed: closed}, func() error {
			close(pool)
			return nil
		})
	}()
	address := listener.Addr().String()
	slow, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := slow.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := io.WriteString(slow, "GET / HTTP/1.1\r\nHost: "); err != nil {
		t.Fatal(err)
	}
	if err := slow.SetReadDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var header [1]byte
	if _, err := slow.Read(header[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("header deadline should disconnect incomplete request, got %v", err)
	}
	client := &http.Client{Timeout: 8 * time.Second}
	defer client.CloseIdleConnections()
	response := make(chan error, 1)
	go func() {
		result, err := client.Get("http://" + address)
		if err == nil {
			if result.StatusCode != http.StatusNoContent {
				err = fmt.Errorf("active request returned HTTP %d before pool close", result.StatusCode)
			}
			err = errors.Join(err, result.Body.Close())
		}
		response <- err
	}()
	select {
	case <-reached:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not reach the handler")
	}
	cancel()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("listener did not stop accepting requests")
	}
	refused, err := net.DialTimeout("tcp", address, time.Second)
	if err == nil {
		if err := refused.Close(); err != nil {
			t.Error(err)
		}
		t.Fatal("listener accepted a new connection during drain")
	}
	select {
	case <-pool:
		t.Fatal("pool closed before in-flight request finished")
	default:
	}
	close(release)
	if err := <-response; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not finish draining")
	}
	select {
	case <-pool:
	default:
		t.Fatal("pool did not close after draining")
	}
	t.Run("application startup and shutdown", func(t *testing.T) {
		t.Setenv("DB_TYPE", "sqlite")
		t.Setenv("DB_PATH", ":memory:")
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stopped := make(chan error, 1)
		go func() {
			stopped <- run(ctx, func(context.Context) (net.Listener, error) { return listener, nil })
		}()
		client := &http.Client{Timeout: 5 * time.Second}
		defer client.CloseIdleConnections()
		result, err := client.Get("http://" + listener.Addr().String() + "/health-check/readiness")
		if err != nil {
			t.Fatal(err)
		}
		if err := result.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if result.StatusCode != http.StatusOK {
			t.Errorf("application readiness returned %d, want 200", result.StatusCode)
		}
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Fatalf("application shutdown: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("application did not shut down")
		}
	})

	t.Run("serve failure still terminates", func(t *testing.T) {
		t.Setenv("DB_TYPE", "sqlite")
		t.Setenv("DB_PATH", ":memory:")
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
		err = run(context.Background(), func(context.Context) (net.Listener, error) {
			return listener, nil
		})
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("serving on a closed listener returned %v, want net.ErrClosed", err)
		}
	})

	t.Run("startup failures", func(t *testing.T) {
		t.Setenv("DB_TYPE", "sqlite")
		root := t.TempDir()
		readOnly := filepath.Join(root, "readonly.sqlite")
		if err := os.WriteFile(readOnly, nil, 0600); err != nil {
			t.Fatal(err)
		}
		unavailable := errors.New("listener unavailable")
		tests := []struct {
			name, path, stage string
			wantListen        bool
		}{
			{"invalid database parameters", ":memory:?mode=%kk", "open database", false},
			{"missing read-only database", "file:" + filepath.Join(root, "missing.sqlite") + "?mode=ro", "open database", false},
			{"migration denied", "file:" + readOnly + "?mode=ro", "migrate database", false},
			{"listener denied", ":memory:", "listen for HTTP", true},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				t.Setenv("DB_PATH", test.path)
				err := run(context.Background(), func(context.Context) (net.Listener, error) {
					return nil, unavailable
				})
				if err == nil || !strings.Contains(err.Error(), test.stage) || errors.Is(err, unavailable) != test.wantListen {
					t.Fatalf("startup error = %v, want failure at %s", err, test.stage)
				}
			})
		}
	})

	t.Run("default engine reports invalid PostgreSQL configuration", func(t *testing.T) {
		t.Setenv("DB_TYPE", "")
		t.Setenv("DATABASE_URL", "postgres://%invalid")
		err := run(context.Background(), func(context.Context) (net.Listener, error) {
			t.Error("HTTP listener was reached despite invalid database configuration")
			return nil, net.ErrClosed
		})
		if err == nil || !strings.Contains(err.Error(), "open PostgreSQL client") {
			t.Fatalf("startup error = %v, want a PostgreSQL setup failure", err)
		}
	})
	t.Run("stalled database startup observes shutdown", func(t *testing.T) {
		var listenerConfig net.ListenConfig
		listener, err := listenerConfig.Listen(t.Context(), "tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		tcp, ok := listener.(*net.TCPListener)
		if !ok {
			t.Fatal("local listener is not TCP")
		}
		if err := tcp.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DB_TYPE", "postgres")
		t.Setenv("DATABASE_URL", "postgres://fixture:fixture@"+listener.Addr().String()+"/fixture?sslmode=disable")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		startedHTTP := make(chan struct{}, 1)
		done := make(chan error, 1)
		go func() {
			done <- run(ctx, func(context.Context) (net.Listener, error) {
				startedHTTP <- struct{}{}
				return nil, net.ErrClosed
			})
		}()
		peer, err := tcp.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = peer.Close() })
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("stalled PostgreSQL startup returned %v, want cancellation", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("stalled PostgreSQL startup did not return after cancellation")
		}
		select {
		case <-startedHTTP:
			t.Fatal("HTTP listener opened despite canceled startup")
		default:
		}
	})
}

func testBookingService(db repositories.DBClient, now func() time.Time) *services.BookingService {
	appointments := repositories.NewAppointmentRepository(db)
	return services.NewBookingService(appointments, repositories.NewServiceRepository(db),
		repositories.NewProfessionalRepository(db), repositories.NewAvailabilityRepository(db), appointments, now)
}

func availabilityTestDB(t *testing.T) repositories.DBClient {
	t.Helper()
	db := accountTestDB(t)
	if err := db.AutoMigrate(&appointment.Appointment{}, &appointment.Availability{}, &service.Service{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func createAvailabilityOffering(t *testing.T, db repositories.DBClient, companyID *uuid.UUID, duration int) (uuid.UUID, uuid.UUID) {
	t.Helper()
	professionalID, serviceID, accountID := uuid.New(), uuid.New(), uuid.New()
	rows := []interface{}{
		&user.User{ID: accountID, Email: accountID.String() + "@example.test", Name: "Provider", Role: "professional"},
		&user.Professional{ID: professionalID, UserID: accountID, Name: "Provider", CompanyID: companyID},
		&service.Service{ID: serviceID, Name: "Session", Duration: duration, IndependentProfessionalID: &professionalID},
	}
	for _, row := range rows {
		if err := db.Create(row); err != nil {
			t.Fatal(err)
		}
	}
	return professionalID, serviceID
}

func availabilityRoute(professionalID, serviceID, query string) string {
	return "/professionals/" + url.PathEscape(professionalID) + "/services/" + url.PathEscape(serviceID) + "/availability" + query
}

func requestAvailability(router http.Handler, path, token string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	result := httptest.NewRecorder()
	router.ServeHTTP(result, request)
	return result
}

// A customer can only see times for the chosen independent provider and offering.
func TestRouter_ListsOnlyBookableOfferings(t *testing.T) {
	db := availabilityTestDB(t)
	clock := func() time.Time { return time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC) }
	router := customerTestRouter(db, db, db, clock)
	createCustomerFixture(t, db, "availability@example.test", "client")
	token := loginCustomerFixture(t, router, "availability@example.test")
	professionalID, serviceID := createAvailabilityOffering(t, db, nil, 30)
	companyID := uuid.New()
	employeeID, staffService := createAvailabilityOffering(t, db, &companyID, 30)
	invalidProfessionalID, invalidService := createAvailabilityOffering(t, db, nil, 17)
	unlinkedID := uuid.New()
	if err := db.Create(&service.Service{ID: unlinkedID, Name: "Unlinked", Duration: 30}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&appointment.Availability{ID: uuid.New(), ProfessionalID: professionalID, DayOfWeek: "monday", StartTime: "09:00", EndTime: "10:00"}); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name                      string
		professionalID, serviceID uuid.UUID
		date                      string
		starts                    []time.Time
	}{
		{"configured", professionalID, serviceID, "2026-12-07", []time.Time{clock().Add(time.Hour), clock().Add(75 * time.Minute), clock().Add(90 * time.Minute)}},
		{"closed day", professionalID, serviceID, "2026-12-08", []time.Time{}},
		{"unknown", professionalID, uuid.New(), "2026-12-07", nil},
		{"mismatch", professionalID, staffService, "2026-12-07", nil},
		{"unlinked", professionalID, unlinkedID, "2026-12-07", nil},
		{"company", employeeID, staffService, "2026-12-07", nil},
		{"duration", invalidProfessionalID, invalidService, "2026-12-07", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := requestAvailability(router, availabilityRoute(tc.professionalID.String(), tc.serviceID.String(), "?date="+tc.date), token)
			if tc.starts == nil {
				requireCustomerError(t, result, http.StatusNotFound, "offering_not_found", "")
				return
			}
			var got appointment_handler.AvailableSlotsResponse
			if err := json.Unmarshal(result.Body.Bytes(), &got); err != nil || result.Code != http.StatusOK {
				t.Fatalf("want offering response, got %d %s", result.Code, result.Body)
			}
			if got.ProfessionalID != tc.professionalID || got.ServiceID != tc.serviceID || got.Date != tc.date || got.DurationMinutes != 30 ||
				got.StartTimes == nil || !slices.EqualFunc(got.StartTimes, tc.starts, time.Time.Equal) || result.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("want exact available times and a no-store response, got %+v, headers %v", got, result.Header())
			}
		})
	}
}

// Unusable IDs, dates and principals must be rejected before offering information is returned.
func TestRouter_ValidatesAvailabilityRequests(t *testing.T) {
	db := availabilityTestDB(t)
	clock := func() time.Time { return time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC) }
	router := customerTestRouter(db, db, db, clock)
	createCustomerFixture(t, db, "schedule-client@example.test", "client")
	token := loginCustomerFixture(t, router, "schedule-client@example.test")
	createCustomerFixture(t, db, "schedule-pro@example.test", "professional")
	staffToken := loginCustomerFixture(t, router, "schedule-pro@example.test")
	professionalID, serviceID := createAvailabilityOffering(t, db, nil, 30)
	pid, sid := professionalID.String(), serviceID.String()
	cases := []struct {
		name, pid, sid, query, token string
		status                       int
		code, challenge              string
	}{
		{"canonical", pid, sid, "?date=2026-12-07", token, 200, "", ""},
		{"uppercase", strings.ToUpper(pid), strings.ToUpper(sid), "?date=2026-12-20", token, 200, "", ""},
		{"zero", uuid.Nil.String(), sid, "?date=2026-12-07", token, 400, "invalid_request", ""},
		{"whitespace", pid, " " + sid, "?date=2026-12-07", token, 400, "invalid_request", ""},
		{"hyphenless", strings.ReplaceAll(pid, "-", ""), sid, "?date=2026-12-07", token, 400, "invalid_request", ""},
		{"malformed", pid, "invalid", "?date=2026-12-07", token, 400, "invalid_request", ""},
		{"missing", pid, sid, "", token, 400, "invalid_request", ""},
		{"repeated", pid, sid, "?date=2026-12-07&date=2026-12-08", token, 400, "invalid_request", ""},
		{"short", pid, sid, "?date=2026-12-7", token, 400, "invalid_request", ""},
		{"calendar", pid, sid, "?date=2026-12-32", token, 400, "invalid_request", ""},
		{"yesterday", pid, sid, "?date=2026-12-06", token, 400, "invalid_request", ""},
		{"day 14", pid, sid, "?date=2026-12-21", token, 400, "invalid_request", ""},
		{"anonymous", pid, sid, "?date=2026-12-07", "", 401, "unauthorized", "Bearer"},
		{"professional", pid, sid, "?date=2026-12-07", staffToken, 403, "forbidden", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := requestAvailability(router, availabilityRoute(tc.pid, tc.sid, tc.query), tc.token)
			if tc.status != http.StatusOK {
				requireCustomerError(t, result, tc.status, tc.code, tc.challenge)
				return
			}
			if result.Code != tc.status {
				t.Fatalf("want %d, got %d %s", tc.status, result.Code, result.Body)
			}
		})
	}
}

func bookingTestDB(t *testing.T) repositories.DBClient {
	t.Helper()
	db := availabilityTestDB(t)
	if err := db.AutoMigrate(&appointment.Claim{}); err != nil {
		t.Fatal(err)
	}
	if err := repositories.MigrateProfessionalScheduleGuardV1(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func bookingClock() time.Time { return time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC) }

func bookingBody(professionalID, serviceID uuid.UUID, start string) string {
	return fmt.Sprintf(`{"professional_id":%q,"service_id":%q,"start_time":%q}`, professionalID, serviceID, start)
}

func sendBooking(router http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/appointments", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	return response
}

func bookingHours(t *testing.T, db repositories.DBClient, professionalID uuid.UUID, start, end string) {
	t.Helper()
	row := appointment.Availability{ID: uuid.New(), ProfessionalID: professionalID, DayOfWeek: "monday", StartTime: start, EndTime: end}
	if err := db.Create(&row); err != nil {
		t.Fatal(err)
	}
}

func bookingRows(t *testing.T, db repositories.DBClient, appointments, claims int) {
	t.Helper()
	var booked []appointment.Appointment
	var reserved []appointment.Claim
	if err := db.Find(&booked); err != nil {
		t.Fatal(err)
	}
	if err := db.Find(&reserved); err != nil {
		t.Fatal(err)
	}
	if len(booked) != appointments || len(reserved) != claims {
		t.Fatalf("expected %d appointments and %d claims, got %d and %d", appointments, claims, len(booked), len(reserved))
	}
}

// A confirmed appointment belongs to the authenticated customer and removes overlapping starts.
func TestRouter_BooksAndListsOwnedAppointment(t *testing.T) {
	db := bookingTestDB(t)
	router := customerTestRouter(db, db, db, bookingClock)
	customer := createCustomerFixture(t, db, "booker@example.test", "client")
	token := loginCustomerFixture(t, router, "booker@example.test")
	pro, svc := createAvailabilityOffering(t, db, nil, 30)
	bookingHours(t, db, pro, "09:00", "10:00")
	path := availabilityRoute(pro.String(), svc.String(), "?date=2026-12-07")
	slots := requestAvailability(router, path, token)
	var open appointment_handler.AvailableSlotsResponse
	if err := json.Unmarshal(slots.Body.Bytes(), &open); err != nil || slots.Code != 200 || len(open.StartTimes) != 3 {
		t.Fatalf("expected three available slots, got %d %s", slots.Code, slots.Body)
	}
	chosen := open.StartTimes[0]
	created := sendBooking(router, token, bookingBody(pro, svc, chosen.Format(time.RFC3339)))
	var booked appointment.Appointment
	if err := json.Unmarshal(created.Body.Bytes(), &booked); err != nil || created.Code != 201 ||
		booked.ID == uuid.Nil || booked.ClientID != customer || booked.ProfessionalID != pro || booked.ServiceID != svc ||
		!booked.StartTime.Equal(chosen) || !booked.EndTime.Equal(chosen.Add(30*time.Minute)) ||
		booked.Status != "scheduled" || booked.CreatedAt.IsZero() {
		t.Fatalf("expected fully populated booking, got %d %s", created.Code, created.Body)
	}
	mine := callCustomerList(router, customer, "Bearer "+token)
	var listed []appointment.Appointment
	if err := json.Unmarshal(mine.Body.Bytes(), &listed); err != nil || mine.Code != 200 || len(listed) != 1 {
		t.Fatalf("expected the new appointment in the owner list, got %d %s", mine.Code, mine.Body)
	}
	persisted := listed[0]
	if persisted.ID != booked.ID || persisted.ClientID != customer || persisted.ProfessionalID != pro || persisted.ServiceID != svc ||
		!persisted.StartTime.Equal(chosen) || !persisted.EndTime.Equal(chosen.Add(30*time.Minute)) {
		t.Fatalf("expected persisted booking identifiers and times in the owner list, got %+v", persisted)
	}
	remaining := requestAvailability(router, path, token)
	if err := json.Unmarshal(remaining.Body.Bytes(), &open); err != nil || remaining.Code != 200 ||
		len(open.StartTimes) != 1 || !open.StartTimes[0].Equal(booked.EndTime) {
		t.Fatalf("expected only the adjacent slot left, got %d %s", remaining.Code, remaining.Body)
	}
	bookingRows(t, db, 1, 2)
}

// Invalid input and non-customer sessions cannot create appointments or claims.
func TestRouter_RejectsLegacyAndInvalidBookingRequests(t *testing.T) {
	db := bookingTestDB(t)
	router := customerTestRouter(db, db, db, bookingClock)
	createCustomerFixture(t, db, "booker@example.test", "client")
	createCustomerFixture(t, db, "staff@example.test", "professional")
	token := loginCustomerFixture(t, router, "booker@example.test")
	staff := loginCustomerFixture(t, router, "staff@example.test")
	pro, svc := createAvailabilityOffering(t, db, nil, 30)
	bookingHours(t, db, pro, "07:00", "10:00")
	valid := bookingBody(pro, svc, "2026-12-07T09:00:00Z")
	wrongProvider := uuid.New()
	const oversizedBodyLength = 4097
	tests := []struct {
		name, token, body, code, challenge string
		status                             int
	}{
		{"caller chooses customer", token, valid[:len(valid)-1] + `,"client_id":"` + uuid.NewString() + `"}`, "invalid_request", "", 400},
		{"anonymous", "", valid, "unauthorized", "Bearer", 401},
		{"other role", staff, valid, "forbidden", "", 403},
		{"off grid", token, bookingBody(pro, svc, "2026-12-07T09:01:00Z"), "invalid_request", "", 400},
		{"noncanonical timezone", token, bookingBody(pro, svc, "2026-12-07T09:00:00+00:00"), "invalid_request", "", 400},
		{"not a time", token, bookingBody(pro, svc, "bad"), "invalid_request", "", 400},
		{"past within day", token, bookingBody(pro, svc, "2026-12-07T07:30:00Z"), "slot_unavailable", "", 409},
		{"past date", token, bookingBody(pro, svc, "2026-12-06T09:00:00Z"), "invalid_request", "", 400},
		{"off grid before offering lookup", token, bookingBody(wrongProvider, svc, "2026-12-07T09:01:00Z"), "invalid_request", "", 400},
		{"wrong provider", token, bookingBody(wrongProvider, svc, "2026-12-07T09:00:00Z"), "offering_not_found", "", 404},
		{"end after hours", token, bookingBody(pro, svc, "2026-12-07T09:45:00Z"), "slot_unavailable", "", 409},
		{"oversized", token, valid + strings.Repeat(" ", oversizedBodyLength-len(valid)), "invalid_request", "", 400},
		{"duplicate key", token, valid[:len(valid)-1] + `,"start_time":"2026-12-07T09:15:00Z"}`, "invalid_request", "", 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requireCustomerError(t, sendBooking(router, tt.token, tt.body), tt.status, tt.code, tt.challenge)
		})
	}
	bookingRows(t, db, 0, 0)

	t.Run("start elapsed during schedule reads", func(t *testing.T) {
		now := time.Date(2026, 12, 7, 8, 59, 59, 0, time.UTC)
		authService := services.NewAuthService(repositories.NewUserRepository(db), repositories.NewSessionRepository(db), bookingClock)
		appointments := repositories.NewAppointmentRepository(db)
		store := bookingReadHook{BookingScheduleStore: appointments, afterRead: func() {
			now = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
		}}
		bookingService := services.NewBookingService(appointments, repositories.NewServiceRepository(db),
			repositories.NewProfessionalRepository(db), repositories.NewAvailabilityRepository(db),
			store, func() time.Time { return now })
		expiring := newRouter(authService, bookingService, nil, nil)
		requireCustomerError(t, sendBooking(expiring, token, valid), http.StatusConflict, "slot_unavailable", "")
		bookingRows(t, db, 0, 0)
	})
}

type bookingReadHook struct {
	appointment.BookingScheduleStore
	afterRead func()
}

func (s bookingReadHook) WithBooking(ctx context.Context, professionalID uuid.UUID, run func(appointment.BookingScheduleTx) error) error {
	return s.BookingScheduleStore.WithBooking(ctx, professionalID, func(tx appointment.BookingScheduleTx) error {
		return run(bookingReadHookTx{BookingScheduleTx: tx, afterRead: s.afterRead})
	})
}

type bookingReadHookTx struct {
	appointment.BookingScheduleTx
	afterRead func()
}

func (tx bookingReadHookTx) ListScheduled(ctx context.Context, professionalID uuid.UUID, from, to time.Time) ([]*appointment.Appointment, error) {
	rows, err := tx.BookingScheduleTx.ListScheduled(ctx, professionalID, from, to)
	if err == nil {
		tx.afterRead()
	}
	return rows, err
}

type refusedBookingWrite struct {
	repositories.DBClient
	err error
}

func (db refusedBookingWrite) TransactionWithOptions(context.Context, *sql.TxOptions, func(repositories.DBClient) error) error {
	return db.err
}

// Booking errors map to stable public codes without putting storage details in the response or logs.
func TestRouter_HandlesBookingStorageErrors(t *testing.T) {
	db := bookingTestDB(t)
	base := customerTestRouter(db, db, db, bookingClock)
	createCustomerFixture(t, db, "booker@example.test", "client")
	token := loginCustomerFixture(t, base, "booker@example.test")
	pro, svc := createAvailabilityOffering(t, db, nil, 30)
	bookingHours(t, db, pro, "09:00", "10:00")
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	const private = "SELECT confidential FROM accounts"
	tests := []struct {
		name, code string
		err        error
		status     int
	}{
		{"temporarily unavailable", "unavailable", fmt.Errorf("%s: %w", private, context.DeadlineExceeded), 503},
		{"unexpected write error", "internal_error", errors.New(private), 500},
		{"temporary PostgreSQL error", "unavailable", fmt.Errorf("write appointment: %w", &pgconn.PgError{Code: "57P03", Message: private}), 503},
		{"PostgreSQL guard unavailable", "unavailable", &pgconn.PgError{Code: "55P03", Message: private}, 503},
		{"PostgreSQL guard deadlock", "unavailable", &pgconn.PgError{Code: "40P01", Message: private}, 503},
		{"PostgreSQL guard serialization failure", "unavailable", &pgconn.PgError{Code: "40001", Message: private}, 503},
		{"PostgreSQL guard query canceled", "unavailable", &pgconn.PgError{Code: "57014", Message: private}, 503},
		{"PostgreSQL connection lost after write", "unavailable", fmt.Errorf("%s: %w", private, io.ErrUnexpectedEOF), 503},
		{"PostgreSQL connection retries exhausted", "unavailable", fmt.Errorf("%s: %w", private, driver.ErrBadConn), 503},
		{"permanent PostgreSQL error", "internal_error", fmt.Errorf("write appointment: %w", &pgconn.PgError{Code: "23503", Message: private}), 500},
		{"invalid stored hours", "internal_error", nil, 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs.Reset()
			router := base
			if tt.err != nil {
				router = customerTestRouter(db, db, refusedBookingWrite{DBClient: db, err: tt.err}, bookingClock)
			} else {
				bookingHours(t, db, pro, private, "10:00")
			}
			response := sendBooking(router, token, bookingBody(pro, svc, "2026-12-07T09:00:00Z"))
			requireCustomerError(t, response, tt.status, tt.code, "")
			var failure handlers.ErrorResponse
			if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil {
				t.Fatal(err)
			}
			var entry struct {
				RequestID string `json:"request_id"`
				Operation string `json:"operation_id"`
				Code      string `json:"error"`
				Status    int    `json:"status"`
			}
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil || entry.RequestID != failure.RequestID ||
				entry.Operation != "bookAppointment" || entry.Status != tt.status || entry.Code != tt.code ||
				strings.Contains(logs.String()+response.Body.String(), private) {
				t.Fatal("expected a matching structured error with no private storage detail")
			}
			bookingRows(t, db, 0, 0)
		})
	}
}

const providerServicesPath = "/professionals/me/services"

func providerTestRouter(db repositories.DBClient, now func() time.Time) *gin.Engine {
	authService := services.NewAuthService(repositories.NewUserRepository(db), repositories.NewSessionRepository(db), now)
	providerService := services.NewProviderService(repositories.NewProfessionalRepository(db), repositories.NewServiceRepository(db))
	return newRouter(authService, testBookingService(db, now), providerService, nil)
}

func createProviderProfile(t *testing.T, db repositories.DBClient, userID uuid.UUID, companyID *uuid.UUID) uuid.UUID {
	t.Helper()
	profile := user.Professional{ID: uuid.New(), UserID: userID, Name: "Fixture", CompanyID: companyID}
	if err := db.WithContext(t.Context()).Create(&profile); err != nil {
		t.Fatal(err)
	}
	return profile.ID
}

func providerRequest(router http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	return response
}

type providerFixtureRow struct {
	ProfessionalIDs           *string
	CreatedAt                 time.Time
	ID                        uuid.UUID
	IndependentProfessionalID *uuid.UUID
	Name                      string
	Description               *string
	Price                     float64
	Duration                  int
}

func (providerFixtureRow) TableName() string { return "services" }

// Persisted service ownership applies across every page, including legacy rows.
func TestRouter_ListsOnlyOwnedServices(t *testing.T) {
	db := availabilityTestDB(t)
	router := providerTestRouter(db, bookingClock)
	const ownerEmail = "list-owner@example.test"
	owner := createProviderProfile(t, db, createCustomerFixture(t, db, ownerEmail, "professional"), nil)
	token := loginCustomerFixture(t, router, ownerEmail)
	const emptyEmail = "list-empty@example.test"
	createProviderProfile(t, db, createCustomerFixture(t, db, emptyEmail, "professional"), nil)
	emptyToken := loginCustomerFixture(t, router, emptyEmail)
	foreign := createProviderProfile(t, db, createCustomerFixture(t, db, "list-foreign@example.test", "professional"), nil)

	insert := func(index int, profileID *uuid.UUID, description *string) uuid.UUID {
		t.Helper()
		id := uuid.MustParse(fmt.Sprintf("00000000-0000-0000-0000-%012d", index))
		row := providerFixtureRow{ID: id, IndependentProfessionalID: profileID, Name: "Session", Description: description, Price: 12.50, Duration: 30}
		if err := db.WithContext(t.Context()).Create(&row); err != nil {
			t.Fatal(err)
		}
		return id
	}
	description := "An appointment"
	owned := []uuid.UUID{insert(2, &owner, nil)}
	insert(3, &foreign, &description)
	insert(5, nil, &description)
	for index := 6; index <= 104; index += 2 {
		owned = append(owned, insert(index, &owner, &description))
	}

	list := func(token, query string) (provider_handler.OwnedServicePage, []uuid.UUID) {
		t.Helper()
		got := providerRequest(router, http.MethodGet, providerServicesPath+query, token, "")
		var page provider_handler.OwnedServicePage
		if err := json.Unmarshal(got.Body.Bytes(), &page); err != nil || got.Code != http.StatusOK ||
			got.Header().Get("Cache-Control") != "no-store" || page.Items == nil {
			t.Fatalf("expected service page with no-store and an items array, got HTTP %d: %s (%v)", got.Code, got.Body, err)
		}
		ids := make([]uuid.UUID, 0, len(page.Items))
		for _, item := range page.Items {
			ids = append(ids, item.ID)
		}
		return page, ids
	}

	page, ids := list(token, "")
	if !slices.Equal(ids, owned[:50]) || page.NextAfter == nil || *page.NextAfter != owned[49] {
		t.Fatalf("expected first 50 owned service IDs and matching next cursor, got IDs %v and cursor %v", ids, page.NextAfter)
	}
	if first := page.Items[0]; first.ProfessionalID != owner || first.Description != "" ||
		first.Name != "Session" || first.Price != 12.50 || first.DurationMinutes != 30 || page.Items[1].Description != description {
		t.Fatalf("expected owned details with legacy NULL description rendered as empty, got %+v", first)
	}
	last, ids := list(token, "?after="+page.NextAfter.String())
	if !slices.Equal(ids, owned[50:]) || last.NextAfter != nil {
		t.Fatalf("expected last owned service and no next cursor, got IDs %v and cursor %v", ids, last.NextAfter)
	}
	continuation, ids := list(token, "?after=00000000-0000-0000-0000-000000000004")
	if !slices.Equal(ids, owned[1:]) || continuation.NextAfter != nil {
		t.Fatalf("expected continuation after the absent UUID, got IDs %v and cursor %v", ids, continuation.NextAfter)
	}
	empty, ids := list(emptyToken, "")
	if len(ids) != 0 || empty.NextAfter != nil {
		t.Fatalf("expected empty owned service array and no next cursor, got IDs %v and cursor %v", ids, empty.NextAfter)
	}
}

// An owned row that cannot be represented must fail the page as a typed storage error.
func TestRouter_RejectsUnrepresentableOwnedServicePage(t *testing.T) {
	for _, tc := range []struct {
		name  string
		id    uuid.UUID
		price float64
	}{
		{name: "infinite_price", id: uuid.New(), price: math.Inf(1)},
		{name: "zero_id", id: uuid.Nil, price: 12.50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := availabilityTestDB(t)
			router := providerTestRouter(db, bookingClock)
			const email = "list-unrepresentable-owner@example.test"
			owner := createProviderProfile(t, db, createCustomerFixture(t, db, email, "professional"), nil)
			token := loginCustomerFixture(t, router, email)

			row := providerFixtureRow{ID: tc.id, IndependentProfessionalID: &owner, Name: "Legacy", Price: tc.price, Duration: 30}
			if err := db.WithContext(t.Context()).Create(&row); err != nil {
				t.Fatal(err)
			}
			got := providerRequest(router, http.MethodGet, providerServicesPath, token, "")
			failure := requireCustomerError(t, got, http.StatusInternalServerError, "internal_error", "")
			if failure.Message != "Unexpected server error" {
				t.Fatalf("expected a sanitized storage error, got %q", failure.Message)
			}
		})
	}
}

type providerDenialCase struct {
	name      string
	token     string
	status    int
	code      string
	challenge string
}

func providerDenialCases(t *testing.T, db repositories.DBClient) (*gin.Engine, []providerDenialCase) {
	t.Helper()
	return providerDenialCasesWithRouter(t, db, providerTestRouter)
}

func providerDenialCasesWithRouter(t *testing.T, db repositories.DBClient, newFixtureRouter func(repositories.DBClient, func() time.Time) *gin.Engine) (*gin.Engine, []providerDenialCase) {
	t.Helper()
	now := bookingClock().Add(-time.Hour)
	router := newFixtureRouter(db, func() time.Time { return now })

	const expiredEmail = "provider-expired@example.test"
	createProviderProfile(t, db, createCustomerFixture(t, db, expiredEmail, "professional"), nil)
	expired := loginCustomerFixture(t, router, expiredEmail)
	now = bookingClock()

	const replacedEmail = "provider-replaced@example.test"
	createProviderProfile(t, db, createCustomerFixture(t, db, replacedEmail, "professional"), nil)
	replaced := loginCustomerFixture(t, router, replacedEmail)
	loginCustomerFixture(t, router, replacedEmail)

	const customerEmail = "provider-customer@example.test"
	createCustomerFixture(t, db, customerEmail, "client")
	const companyEmail = "provider-company@example.test"
	companyAccount := createCustomerFixture(t, db, companyEmail, "company")
	company := user.Company{ID: uuid.New(), UserID: companyAccount, Name: "Fixture company"}
	if err := db.WithContext(t.Context()).Create(&company); err != nil {
		t.Fatal(err)
	}

	const missingEmail = "provider-missing@example.test"
	createCustomerFixture(t, db, missingEmail, "professional")
	const duplicateEmail = "provider-duplicate@example.test"
	duplicate := createCustomerFixture(t, db, duplicateEmail, "professional")
	createProviderProfile(t, db, duplicate, nil)
	createProviderProfile(t, db, duplicate, nil)
	const affiliatedEmail = "provider-affiliated@example.test"
	createProviderProfile(t, db, createCustomerFixture(t, db, affiliatedEmail, "professional"), &company.ID)

	return router, []providerDenialCase{
		{"missing_session", "", http.StatusUnauthorized, "unauthorized", "Bearer"},
		{"malformed_session", strings.Repeat("+", 43), http.StatusUnauthorized, "unauthorized", "Bearer"},
		{"expired_session", expired, http.StatusUnauthorized, "unauthorized", "Bearer"},
		{"replaced_session", replaced, http.StatusUnauthorized, "unauthorized", "Bearer"},
		{"customer", loginCustomerFixture(t, router, customerEmail), http.StatusForbidden, "forbidden", ""},
		{"company", loginCustomerFixture(t, router, companyEmail), http.StatusForbidden, "forbidden", ""},
		{"missing_profile", loginCustomerFixture(t, router, missingEmail), http.StatusForbidden, "forbidden", ""},
		{"duplicate_profiles", loginCustomerFixture(t, router, duplicateEmail), http.StatusForbidden, "forbidden", ""},
		{"affiliated_profile", loginCustomerFixture(t, router, affiliatedEmail), http.StatusForbidden, "forbidden", ""},
	}
}

// Bearer, account role, and a single independent profile are separate authorization gates.
func TestRouter_RejectsIneligibleProviderSessions(t *testing.T) {
	router, cases := providerDenialCases(t, availabilityTestDB(t))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := providerRequest(router, http.MethodGet, providerServicesPath, tc.token, "")
			requireCustomerError(t, got, tc.status, tc.code, tc.challenge)
			if strings.Contains(got.Body.String(), `"items"`) {
				t.Fatal("denied service listing exposed items")
			}
		})
	}
}

// Invalid cursors cannot broaden the service listing.
func TestRouter_RejectsInvalidServiceCursor(t *testing.T) {
	db := availabilityTestDB(t)
	router := providerTestRouter(db, bookingClock)
	const email = "provider-cursor@example.test"
	createProviderProfile(t, db, createCustomerFixture(t, db, email, "professional"), nil)
	token := loginCustomerFixture(t, router, email)
	cursor := uuid.NewString()
	for _, tc := range []struct {
		name  string
		query string
	}{
		{"unknown", "limit=1"},
		{"repeated", "after=" + cursor + "&after=" + cursor},
		{"blank", "after="},
		{"malformed_uuid", "after=abc"},
		{"malformed_encoding", "after=%ZZ"},
		{"nil_uuid", "after=" + uuid.Nil.String()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := providerRequest(router, http.MethodGet, providerServicesPath+"?"+tc.query, token, "")
			requireCustomerError(t, got, http.StatusBadRequest, "invalid_request", "")
			if strings.Contains(got.Body.String(), `"items"`) {
				t.Fatal("invalid cursor returned service items")
			}
		})
	}
}

// A new offering belongs to the resolved profile and persists at both booking duration limits.
func TestRouter_CreatesOwnedService(t *testing.T) {
	db := availabilityTestDB(t)
	router := providerTestRouter(db, bookingClock)
	const email = "provider-create@example.test"
	account := createCustomerFixture(t, db, email, "professional")
	profile := createProviderProfile(t, db, account, nil)
	token := loginCustomerFixture(t, router, email)
	var firstID uuid.UUID
	for _, duration := range []int{15, 480} {
		payload := fmt.Sprintf(`{"name":"  Consultation  ","description":"","price":0,"duration_minutes":%d}`, duration)
		got := providerRequest(router, http.MethodPost, providerServicesPath, token, payload)
		var owned provider_handler.OwnService
		if err := json.Unmarshal(got.Body.Bytes(), &owned); err != nil || got.Code != http.StatusCreated ||
			got.Header().Get("Cache-Control") != "no-store" || owned.ID == uuid.Nil ||
			owned.ProfessionalID != profile || owned.Name != "Consultation" ||
			owned.Description != "" || owned.Price != 0 || owned.DurationMinutes != duration {
			t.Fatalf("expected new service for profile %s at %d minutes, got HTTP %d: %s (%v)", profile, duration, got.Code, got.Body, err)
		}
		if owned.ID == firstID {
			t.Fatal("distinct services must have distinct IDs")
		}
		firstID = owned.ID

		var stored providerFixtureRow
		if err := db.WithContext(t.Context()).Where("id = ?", owned.ID).First(&stored); err != nil {
			t.Fatal(err)
		}
		if stored.IndependentProfessionalID == nil || *stored.IndependentProfessionalID != profile ||
			stored.Name != "Consultation" || stored.Description == nil || *stored.Description != "" ||
			stored.Price != 0 || stored.Duration != duration || stored.CreatedAt.IsZero() {
			t.Fatalf("expected durable service details and creation timestamp for profile %s, got %+v", profile, stored)
		}
	}
}

// Authentication, strict body parsing, and input caps prevent unauthorized or invalid service creation.
func TestRouter_RejectsInvalidOwnedServiceCreation(t *testing.T) {
	db := availabilityTestDB(t)
	router, cases := providerDenialCases(t, db)
	const valid = `{"name":"Session","description":"Details","price":15,"duration_minutes":15}`
	checkCount := func(want int) {
		t.Helper()
		var rows []providerFixtureRow
		if err := db.WithContext(t.Context()).Find(&rows); err != nil || len(rows) != want {
			t.Fatalf("expected %d persisted service rows, got %d (%v)", want, len(rows), err)
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := providerRequest(router, http.MethodPost, providerServicesPath, tc.token, valid)
			requireCustomerError(t, got, tc.status, tc.code, tc.challenge)
			checkCount(0)
		})
	}

	const email = "provider-invalid-create@example.test"
	createProviderProfile(t, db, createCustomerFixture(t, db, email, "professional"), nil)
	token := loginCustomerFixture(t, router, email)
	var invalid = []struct {
		name string
		body string
	}{
		{"missing_name", strings.Replace(valid, `"name":"Session",`, "", 1)},
		{"missing_description", strings.Replace(valid, `"description":"Details",`, "", 1)},
		{"missing_price", strings.Replace(valid, `"price":15,`, "", 1)},
		{"missing_duration", strings.Replace(valid, `,"duration_minutes":15`, "", 1)},
		{"null_name", strings.Replace(valid, `"Session"`, "null", 1)},
		{"null_description", strings.Replace(valid, `"Details"`, "null", 1)},
		{"null_price", strings.Replace(valid, `"price":15`, `"price":null`, 1)},
		{"null_duration", strings.Replace(valid, `"duration_minutes":15`, `"duration_minutes":null`, 1)},
		{"unknown", `{"extra":0,` + valid[1:]},
		{"duplicate", `{"name":"Repeated",` + valid[1:]},
		{"owner", `{"professional_id":"` + uuid.NewString() + `",` + valid[1:]},
		{"legacy_owner", `{"independent_professional_id":"` + uuid.NewString() + `",` + valid[1:]},
		{"legacy_array", `{"professional_ids":[],` + valid[1:]},
		{"invalid_utf8", strings.Replace(valid, "Session", "\xff", 1)},
		{"trailing_json", valid + " {}"},
		{"invalid_syntax", valid[:len(valid)-1]},
		{"name_scalar", strings.Replace(valid, `"Session"`, "1", 1)},
		{"description_scalar", strings.Replace(valid, `"Details"`, "false", 1)},
		{"price_scalar", strings.Replace(valid, `"price":15`, `"price":"15"`, 1)},
		{"negative_price", strings.Replace(valid, `"price":15`, `"price":-0.01`, 1)},
		{"above_price_maximum", strings.Replace(valid, `"price":15`, `"price":1000000.01`, 1)},
		{"non_finite_price", strings.Replace(valid, `"price":15`, `"price":1e1000`, 1)},
		{"duration_scalar", strings.Replace(valid, `"duration_minutes":15`, `"duration_minutes":"15"`, 1)},
		{"below_minimum_duration", strings.Replace(valid, `"duration_minutes":15`, `"duration_minutes":0`, 1)},
		{"above_maximum_duration", strings.Replace(valid, `"duration_minutes":15`, `"duration_minutes":495`, 1)},
		{"off_grid_duration", strings.Replace(valid, `"duration_minutes":15`, `"duration_minutes":16`, 1)},
		{"fractional_duration_literal", strings.Replace(valid, `"duration_minutes":15`, `"duration_minutes":15.0`, 1)},
		{"exponent_duration_literal", strings.Replace(valid, `"duration_minutes":15`, `"duration_minutes":1.5e1`, 1)},
		{"overlong_name", strings.Replace(valid, "Session", strings.Repeat("あ", 121), 1)},
		{"overlong_description", strings.Replace(valid, "Details", strings.Repeat("あ", 501), 1)},
		{"blank_name", strings.Replace(valid, "Session", "  ", 1)},
		{"nul_name", strings.Replace(valid, "Session", `a\u0000b`, 1)},
		{"nul_description", strings.Replace(valid, "Details", `a\u0000b`, 1)},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			got := providerRequest(router, http.MethodPost, providerServicesPath, token, tc.body)
			requireCustomerError(t, got, http.StatusBadRequest, "invalid_request", "")
			checkCount(0)
		})
	}

	padded := valid + strings.Repeat(" ", 4096-len(valid))
	got := providerRequest(router, http.MethodPost, providerServicesPath, token, padded)
	if got.Code != http.StatusCreated {
		t.Fatalf("expected the 4096-byte body to create a service, got HTTP %d: %s", got.Code, got.Body)
	}
	checkCount(1)
	got = providerRequest(router, http.MethodPost, providerServicesPath, token, padded+" ")
	requireCustomerError(t, got, http.StatusBadRequest, "invalid_request", "")
	checkCount(1)
}

func insertProviderDetailsFixture(t *testing.T, db repositories.DBClient, owner *uuid.UUID) providerFixtureRow {
	t.Helper()
	oldDescription := "Original details"
	legacyIDs := "{" + uuid.NewString() + "}"
	row := providerFixtureRow{
		ID: uuid.New(), IndependentProfessionalID: owner, Name: "Original",
		Description: &oldDescription, Price: 29.50, Duration: 45, ProfessionalIDs: &legacyIDs,
		CreatedAt: bookingClock(),
	}
	if err := db.WithContext(t.Context()).Create(&row); err != nil {
		t.Fatal(err)
	}
	return row
}

func requireServiceRow(t *testing.T, db repositories.DBClient, want providerFixtureRow) {
	t.Helper()
	var stored providerFixtureRow
	err := db.WithContext(t.Context()).Where("id = ?", want.ID).First(&stored)
	if err != nil || !reflect.DeepEqual(stored, want) {
		t.Fatalf("stored service does not match expected details, got %+v want %+v (%v)", stored, want, err)
	}
}

func serviceDetailsPath(id uuid.UUID) string {
	return providerServicesPath + "/" + id.String() + "/details"
}

// A details replacement can change only owned customer-facing service metadata.
func TestRouter_ReplacesOnlyOwnedServiceDetails(t *testing.T) {
	db := availabilityTestDB(t)
	router, cases := providerDenialCases(t, db)
	const email = "provider-replace@example.test"
	profile := createProviderProfile(t, db, createCustomerFixture(t, db, email, "professional"), nil)
	token := loginCustomerFixture(t, router, email)
	owned := insertProviderDetailsFixture(t, db, &profile)
	path := serviceDetailsPath(owned.ID)
	const valid = `{"name":"  New title  ","description":"","price":0}`

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := providerRequest(router, http.MethodPut, path, tc.token, valid)
			requireCustomerError(t, got, tc.status, tc.code, tc.challenge)
			requireServiceRow(t, db, owned)
		})
	}

	foreignProfile := createProviderProfile(t, db, createCustomerFixture(t, db, "provider-foreign-details@example.test", "professional"), nil)
	foreign := insertProviderDetailsFixture(t, db, &foreignProfile)
	unowned := insertProviderDetailsFixture(t, db, nil)
	missing := providerRequest(router, http.MethodPut, serviceDetailsPath(uuid.New()), token, valid)
	missingError := requireCustomerError(t, missing, http.StatusNotFound, "offering_not_found", "")
	for _, id := range []uuid.UUID{foreign.ID, unowned.ID} {
		got := providerRequest(router, http.MethodPut, serviceDetailsPath(id), token, valid)
		existingError := requireCustomerError(t, got, http.StatusNotFound, "offering_not_found", "")
		if existingError.Message != missingError.Message {
			t.Fatalf("expected the same 404 message for inaccessible and missing services, got %q and %q", existingError.Message, missingError.Message)
		}
	}
	requireServiceRow(t, db, foreign)
	requireServiceRow(t, db, unowned)

	for _, invalidPath := range []string{providerServicesPath + "/bad/details", serviceDetailsPath(uuid.Nil)} {
		got := providerRequest(router, http.MethodPut, invalidPath, token, valid)
		requireCustomerError(t, got, http.StatusBadRequest, "invalid_request", "")
	}
	const boundary = `{"name":"Boundary title","description":"","price":0}`
	padded := boundary + strings.Repeat(" ", 4096-len(boundary))
	for _, tc := range []struct {
		name string
		body string
	}{
		{"missing_name", `{"description":"","price":0}`},
		{"missing_description", `{"name":"Title","price":0}`},
		{"missing_price", `{"name":"Title","description":""}`},
		{"null_name", `{"name":null,"description":"","price":0}`},
		{"null_description", `{"name":"Title","description":null,"price":0}`},
		{"null_price", `{"name":"Title","description":"","price":null}`},
		{"duplicate", `{"price":5,` + valid[1:]},
		{"unknown", `{"extra":0,` + valid[1:]},
		{"owner", `{"professional_id":"` + foreignProfile.String() + `",` + valid[1:]},
		{"legacy_owner", `{"independent_professional_id":"` + foreignProfile.String() + `",` + valid[1:]},
		{"legacy_array", `{"professional_ids":[],` + valid[1:]},
		{"duration", `{"duration_minutes":15,` + valid[1:]},
		{"invalid_utf8", strings.Replace(valid, "New title", "\xff", 1)},
		{"trailing_json", valid + " {}"},
		{"oversized", padded + " "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := providerRequest(router, http.MethodPut, path, token, tc.body)
			requireCustomerError(t, got, http.StatusBadRequest, "invalid_request", "")
			requireServiceRow(t, db, owned)
		})
	}

	want := owned
	empty := ""
	want.Description, want.Price = &empty, 0
	for _, tc := range []struct {
		body string
		name string
	}{
		{valid, "New title"},
		{valid, "New title"},
		{padded, "Boundary title"},
	} {
		want.Name = tc.name
		got := providerRequest(router, http.MethodPut, path, token, tc.body)
		var details provider_handler.OwnService
		if err := json.Unmarshal(got.Body.Bytes(), &details); err != nil || got.Code != http.StatusOK ||
			got.Header().Get("Cache-Control") != "no-store" || details.ID != owned.ID ||
			details.ProfessionalID != profile || details.Name != want.Name ||
			details.Description != "" || details.Price != 0 || details.DurationMinutes != want.Duration {
			t.Fatalf("expected updated details for the same offering and no-store, got HTTP %d: %s (%v)", got.Code, got.Body, err)
		}
		requireServiceRow(t, db, want)
	}
}

type providerStorageFailure struct {
	repositories.DBClient
	attempts    *int
	affected    *int64
	beforeWrite error
	readBack    error
}

func (f providerStorageFailure) Transaction(ctx context.Context, run func(repositories.DBClient) error) error {
	return f.DBClient.Transaction(ctx, func(tx repositories.DBClient) error {
		*f.attempts++
		if f.beforeWrite != nil {
			return f.beforeWrite
		}
		injected := f
		injected.DBClient = tx
		return run(injected)
	})
}

func (f providerStorageFailure) Where(query any, args ...any) repositories.DBClient {
	f.DBClient = f.DBClient.Where(query, args...)
	return f
}

func (f providerStorageFailure) SelectColumns(columns []string) repositories.DBClient {
	f.DBClient = f.DBClient.SelectColumns(columns)
	return f
}

func (f providerStorageFailure) UpdateFields(model any, fields map[string]any) (int64, error) {
	affected, err := f.DBClient.UpdateFields(model, fields)
	*f.affected += affected
	return affected, err
}

func (f providerStorageFailure) First(dest any, conditions ...any) error {
	if f.readBack != nil {
		return f.readBack
	}
	return f.DBClient.First(dest, conditions...)
}

// Storage failures must be sanitized, unretried, and leave the previous details durable.
func TestRouter_MapsProviderStorageFailures(t *testing.T) {
	db := availabilityTestDB(t)
	const email = "provider-storage-failure@example.test"
	profile := createProviderProfile(t, db, createCustomerFixture(t, db, email, "professional"), nil)
	owned := insertProviderDetailsFixture(t, db, &profile)
	authService := services.NewAuthService(repositories.NewUserRepository(db), repositories.NewSessionRepository(db), bookingClock)
	token := loginCustomerFixture(t, providerTestRouter(db, bookingClock), email)
	const private = "private SQL and service details"
	previousLogger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	for _, tc := range []struct {
		name        string
		beforeWrite error
		readBack    error
		status      int
		code        string
		affected    int64
	}{
		{"before_update", fmt.Errorf("%s: %w", private, context.DeadlineExceeded), nil, http.StatusServiceUnavailable, "unavailable", 0},
		{"read_back", nil, errors.New(private), http.StatusInternalServerError, "internal_error", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			var attempts int
			var affected int64
			failure := providerStorageFailure{DBClient: db, attempts: &attempts, affected: &affected, beforeWrite: tc.beforeWrite, readBack: tc.readBack}
			providerService := services.NewProviderService(repositories.NewProfessionalRepository(db), repositories.NewServiceRepository(failure))
			router := newRouter(authService, testBookingService(db, bookingClock), providerService, nil)
			const replacement = `{"name":"Updated","description":"Updated details","price":0}`
			got := providerRequest(router, http.MethodPut, serviceDetailsPath(owned.ID), token, replacement)
			requireCustomerError(t, got, tc.status, tc.code, "")
			var response handlers.ErrorResponse
			if err := json.Unmarshal(got.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(logs.String(), response.RequestID) || strings.Count(logs.String(), "request failed") != 1 ||
				strings.Contains(logs.String(), private) || strings.Contains(got.Body.String(), private) {
				t.Fatal("storage failure should emit a single correlated log without private data")
			}
			if attempts != 1 || affected != tc.affected {
				t.Fatalf("expected one transaction callback and %d rows changed inside it, got %d callbacks and %d rows", tc.affected, attempts, affected)
			}
			requireServiceRow(t, db, owned)
		})
	}
}

const weeklyAvailabilityPath = "/professionals/me/availability"

func weeklyAvailabilityTestRouter(db repositories.DBClient, now func() time.Time) *gin.Engine {
	authService := services.NewAuthService(repositories.NewUserRepository(db), repositories.NewSessionRepository(db), now)
	provider := services.NewProviderService(repositories.NewProfessionalRepository(db), repositories.NewServiceRepository(db))
	weekly := services.NewWeeklyAvailabilityService(repositories.NewAvailabilityRepository(db))
	return newRouter(authService, testBookingService(db, now), provider, weekly)
}

func decodeWeeklyResponse(t *testing.T, response *httptest.ResponseRecorder) provider_handler.WeeklyAvailability {
	t.Helper()
	var week provider_handler.WeeklyAvailability
	if err := json.Unmarshal(response.Body.Bytes(), &week); response.Code != http.StatusOK || err != nil ||
		response.Header().Get("Cache-Control") != "no-store" || week.Revision == "" || week.Windows == nil {
		t.Fatalf("expected a no-store weekly schedule, got %d %s (%v)", response.Code, response.Body, err)
	}
	return week
}

// Live routes default off, require an independent owner, and accept only bounded exact JSON.
func TestRouter_ProtectsWeeklyAvailability(t *testing.T) {
	db := bookingTestDB(t)
	router, denials := providerDenialCasesWithRouter(t, db, weeklyAvailabilityTestRouter)
	const email = "availability-policy@example.test"
	owner := createProviderProfile(t, db, createCustomerFixture(t, db, email, "professional"), nil)
	token := loginCustomerFixture(t, router, email)
	bookingHours(t, db, owner, "09:00", "11:00")
	initial := decodeWeeklyResponse(t, providerRequest(router, http.MethodGet, weeklyAvailabilityPath, token, ""))
	const valid = `{"revision":"0","windows":[{"day_of_week":"monday","start_time":"12:00","end_time":"13:00"}]}`

	for _, mode := range []string{"unset", "false"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv(liveAvailabilityEnv, "false")
			if mode == "unset" {
				if err := os.Unsetenv(liveAvailabilityEnv); err != nil {
					t.Fatal(err)
				}
			}
			enabled, err := liveAvailabilityEnabled()
			if err != nil || enabled {
				t.Fatalf("configuration %s must disable availability: enabled=%v, error=%v", mode, enabled, err)
			}
			disabled := providerTestRouter(db, bookingClock)
			for _, method := range []string{http.MethodGet, http.MethodPut} {
				if got := providerRequest(disabled, method, weeklyAvailabilityPath, token, valid); got.Code != http.StatusNotFound {
					t.Errorf("%s on disabled route returned %d, want 404", method, got.Code)
				}
			}
		})
	}
	t.Run("invalid_startup", func(t *testing.T) {
		t.Setenv(liveAvailabilityEnv, "TRUE")
		err := run(t.Context(), func(context.Context) (net.Listener, error) {
			t.Error("HTTP listener opened with invalid feature configuration")
			return nil, net.ErrClosed
		})
		if err == nil || !strings.Contains(err.Error(), liveAvailabilityEnv) {
			t.Fatalf("expected invalid availability configuration, got %v", err)
		}
	})

	for _, denied := range denials {
		t.Run(denied.name, func(t *testing.T) {
			for _, method := range []string{http.MethodGet, http.MethodPut} {
				requireCustomerError(t, providerRequest(router, method, weeklyAvailabilityPath, denied.token, valid),
					denied.status, denied.code, denied.challenge)
			}
		})
	}
	for name, body := range map[string]string{
		"malformed":          `{"revision":"0","windows":[`,
		"invalid_utf8":       strings.Replace(valid, "monday", "\xff", 1),
		"trailing_document":  valid + `{}`,
		"missing_revision":   `{"windows":[]}`,
		"null_revision":      `{"revision":null,"windows":[]}`,
		"missing_windows":    `{"revision":"0"}`,
		"null_windows":       `{"revision":"0","windows":null}`,
		"null_window":        `{"revision":"0","windows":[null]}`,
		"missing_nested":     `{"revision":"0","windows":[{"day_of_week":"monday","start_time":"09:00"}]}`,
		"null_nested":        strings.Replace(valid, `"12:00"`, "null", 1),
		"duplicate_top":      strings.Replace(valid, `"revision":"0"`, `"revision":"0","revision":"0"`, 1),
		"duplicate_nested":   strings.Replace(valid, `"end_time":"13:00"`, `"end_time":"13:00","end\u005ftime":"13:00"`, 1),
		"foreign_owner":      strings.Replace(valid, `"revision"`, `"professional_id":"`+uuid.NewString()+`","revision"`, 1),
		"nested_owner":       strings.Replace(valid, `"day_of_week"`, `"professional_id":"`+uuid.NewString()+`","day_of_week"`, 1),
		"unknown_nested_key": strings.Replace(valid, `"start_time"`, `"Start_time"`, 1),
		"oversize":           valid + strings.Repeat(" ", handlers.BodyLimit-len(valid)+1),
	} {
		t.Run(name, func(t *testing.T) {
			requireCustomerError(t, providerRequest(router, http.MethodPut, weeklyAvailabilityPath, token, body),
				http.StatusBadRequest, "invalid_request", "")
		})
	}
	current := decodeWeeklyResponse(t, providerRequest(router, http.MethodGet, weeklyAvailabilityPath, token, ""))
	if !reflect.DeepEqual(current, initial) {
		t.Fatalf("denied or malformed requests changed the stored week: got %+v, want %+v", current, initial)
	}
}

// Conditional replacement changes only the caller's week and retains distinct adjacent windows.
func TestRouter_ReplacesWeeklyAvailability(t *testing.T) {
	db := bookingTestDB(t)
	router := weeklyAvailabilityTestRouter(db, bookingClock)
	const emailA, emailB = "weekly-owner-a@example.test", "weekly-owner-b@example.test"
	ownerA := createProviderProfile(t, db, createCustomerFixture(t, db, emailA, "professional"), nil)
	ownerB := createProviderProfile(t, db, createCustomerFixture(t, db, emailB, "professional"), nil)
	tokenA, tokenB := loginCustomerFixture(t, router, emailA), loginCustomerFixture(t, router, emailB)
	bookingHours(t, db, ownerA, "09:10", "11:00")
	seedB := `{"revision":"0","windows":[{"day_of_week":"sunday","start_time":"16:00","end_time":"18:00"}]}`
	weekB := decodeWeeklyResponse(t, providerRequest(router, http.MethodPut, weeklyAvailabilityPath, tokenB, seedB))
	var beforeB []appointment.Availability
	if err := db.Find(&beforeB, "professional_id = ?", ownerB); err != nil || len(beforeB) != 1 {
		t.Fatalf("expected one stored window for owner B: %v (%v)", beforeB, err)
	}

	weekA := decodeWeeklyResponse(t, providerRequest(router, http.MethodGet, weeklyAvailabilityPath, tokenA, ""))
	wantInitial := []provider_handler.WeeklyAvailabilityWindow{{DayOfWeek: "monday", StartTime: "09:10", EndTime: "11:00"}}
	if weekA.Revision != "0" || !slices.Equal(weekA.Windows, wantInitial) {
		t.Fatalf("expected only owner A's initial schedule, got %+v", weekA)
	}
	const editA = `{"revision":"0","windows":[{"day_of_week":"sunday","start_time":"22:00","end_time":"24:00"},{"day_of_week":"monday","start_time":"11:01","end_time":"12:00"},{"day_of_week":"monday","start_time":"09:01","end_time":"11:01"}]}`
	saved := decodeWeeklyResponse(t, providerRequest(router, http.MethodPut, weeklyAvailabilityPath, tokenA, editA))
	revision, err := uuid.Parse(saved.Revision)
	want := []provider_handler.WeeklyAvailabilityWindow{
		{DayOfWeek: "monday", StartTime: "09:01", EndTime: "11:01"},
		{DayOfWeek: "monday", StartTime: "11:01", EndTime: "12:00"},
		{DayOfWeek: "sunday", StartTime: "22:00", EndTime: "24:00"},
	}
	if err != nil || revision.Version() != 4 || revision.String() != saved.Revision || !slices.Equal(saved.Windows, want) {
		t.Fatalf("expected a fresh canonical revision and sorted distinct windows, got %+v (%v)", saved, err)
	}
	requireCustomerError(t, providerRequest(router, http.MethodPut, weeklyAvailabilityPath, tokenA, editA),
		http.StatusConflict, "schedule_revision_conflict", "")

	var tooMany []string
	for i := range 29 {
		tooMany = append(tooMany, fmt.Sprintf(`{"day_of_week":"monday","start_time":"08:%02d","end_time":"08:%02d"}`, i, i+1))
	}
	for name, windows := range map[string]string{
		"overlap":      `[{"day_of_week":"monday","start_time":"01:00","end_time":"04:00"},{"day_of_week":"monday","start_time":"03:00","end_time":"04:00"}]`,
		"bad_midnight": `[{"day_of_week":"monday","start_time":"24:00","end_time":"24:00"}]`,
		"bad_weekday":  `[{"day_of_week":"Monday","start_time":"09:00","end_time":"10:00"}]`,
		"too_many":     "[" + strings.Join(tooMany, ",") + "]",
	} {
		t.Run(name, func(t *testing.T) {
			edit := fmt.Sprintf(`{"revision":%q,"windows":%s}`, saved.Revision, windows)
			requireCustomerError(t, providerRequest(router, http.MethodPut, weeklyAvailabilityPath, tokenA, edit),
				http.StatusBadRequest, "invalid_request", "")
		})
	}
	currentA := decodeWeeklyResponse(t, providerRequest(router, http.MethodGet, weeklyAvailabilityPath, tokenA, ""))
	if !reflect.DeepEqual(currentA, saved) {
		t.Fatalf("failed replacements changed owner A's stored schedule, got %+v, want %+v", currentA, saved)
	}
	currentB := decodeWeeklyResponse(t, providerRequest(router, http.MethodGet, weeklyAvailabilityPath, tokenB, ""))
	var afterB []appointment.Availability
	if err := db.Find(&afterB, "professional_id = ?", ownerB); err != nil ||
		!reflect.DeepEqual(currentB, weekB) || !reflect.DeepEqual(afterB, beforeB) {
		t.Fatalf("owner A changed B's hours or revision: got %+v, rows %+v (%v)", currentB, afterB, err)
	}
}
