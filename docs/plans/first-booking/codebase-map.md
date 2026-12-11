# Codebase map — YouMeet project objective

Reused from `docs/plans/youmeet-objective/codebase-map.md` after verifying its base is an ancestor of this branch. The milestone-specific caller deltas are recorded in the plan.
Mapped 2026-12-11 against HEAD `9afe6ea` and the current working tree. Scope includes `cmd/api`, `internal`, `.amazonq/rules`, `documentation`, and `README.md`. Paths in citations are relative to the repository root.

Blast radius (current entry points) — 10 symbols · 8 direct call sites · 0 Go test files · 4 product HTTP routes · 6 migrated models. This is a baseline for choosing a feature. The impact of a specific change depends on the feature selected.

## Blast radius

| Symbol and definition | Current caller | Current contract |
| --- | --- | --- |
| Auth handler `Register` (`internal/adapters/handlers/auth_handler/auth_handler.go:21`) | `cmd/api/main.go:57` | `POST /auth/register` accepts account details and role. |
| Auth service `Register` (`internal/core/services/auth_service.go:29`) | `internal/adapters/handlers/auth_handler/auth_handler.go:35` | Creates a password-hashed user and attempts a role-specific profile insert. |
| Auth handler `Login` (`internal/adapters/handlers/auth_handler/auth_handler.go:52`) | `cmd/api/main.go:58` | `POST /auth/login` returns user details and a token on password match. |
| Auth service `Login` (`internal/core/services/auth_service.go:88`) | `internal/adapters/handlers/auth_handler/auth_handler.go:64` | Checks credentials and generates a UUID string. |
| Auth service `ValidateToken` (`internal/core/services/auth_service.go:109`) | No caller found in the server composition (`cmd/api/main.go:48`). | Always returns an invalid-token error. |
| Appointment handler `BookAppointment` (`internal/adapters/handlers/appointment_handler/appointment_handler.go:21`) | `cmd/api/main.go:62` | `POST /appointments` accepts service ID, client ID, and start time. |
| Booking service `BookAppointment` (`internal/core/services/booking_service.go:23`) | `internal/adapters/handlers/appointment_handler/appointment_handler.go:28` | Parses RFC3339 and passes a scheduled record to persistence. |
| Appointment handler `GetAppointments` (`internal/adapters/handlers/appointment_handler/appointment_handler.go:37`) | `cmd/api/main.go:63` | `GET /appointments/:clientId` accepts a client UUID in the path. |
| Booking service `GetAppointments` (`internal/core/services/booking_service.go:46`) | `internal/adapters/handlers/appointment_handler/appointment_handler.go:45` | Returns appointments queried by that client ID. |
| Booking service `GetAppointmentsByProfessional` (`internal/core/services/booking_service.go:50`) | No HTTP or service caller found (`cmd/api/main.go:61`). | Delegates to the existing professional lookup in `internal/adapters/repositories/appointment.go:33`. |

The caller counts for the booking and listing paths were cross-checked by searching their references. Two additional HTTP routes serve health checks (`cmd/api/main.go:65`). Startup registers six domain models for migration (`cmd/api/main.go:25`).

## Reusable symbols

| Symbol | Existing behavior |
| --- | --- |
| `User`, `Company`, `Professional` (`internal/core/domain/user/user.go:8`, `:17`, `:25`) | User roles, linked company and professional profiles, optional company membership. |
| `ProfessionalRepository.ListByCompanyID` (`internal/adapters/repositories/user.go:81`) | Queries professionals associated with an existing company ID. |
| `Service` and `ServiceRepository` (`internal/core/domain/service/service.go:8`, `internal/adapters/repositories/service.go:17`) | Service details and professional IDs, with persistence methods for create, get, and list. |
| `Appointment` and `AppointmentRepository` (`internal/core/domain/appointment/appointment.go:8`, `internal/adapters/repositories/appointment.go:17`) | Appointment data, create, lookup by ID, and listing by client or professional. |
| `Availability` and `AvailabilityRepository` (`internal/core/domain/appointment/appointment.go:19`, `internal/adapters/repositories/appointment.go:43`) | Weekly time ranges by professional and methods to write and retrieve them. |

## Prior art

| Objective | Coverage in the current tree |
| --- | --- |
| Company and independent professional profiles (`.amazonq/rules/ProjectObjective.md:11`) | **Partial.** Registration accepts roles for clients, companies, and independent professionals. The currently wired email repository returns a non-nil zero user on a miss, so registration reports duplicate before creating a new account (`internal/core/services/auth_service.go:32`, `internal/adapters/repositories/user.go:27`). The downstream independent registration branch uses a nil company ID, and errors from role-specific profile inserts are discarded. Company-managed employee creation, editing, and deactivation are absent from the API. `internal/core/services/auth_service.go:37`, `:63`, `internal/core/domain/user/user.go:25`, `cmd/api/main.go:54`. |
| Provider service catalog (`.amazonq/rules/ProjectObjective.md:16`) | **Data and persistence only.** The model has name, description, duration, price, and professional IDs. Repositories can create, get, and list records. The model has no explicit provider owner field and there is no catalog or assignment API. `internal/core/domain/service/service.go:8`, `internal/adapters/repositories/service.go:17`, `cmd/api/main.go:54`. |
| Individual calendars and real-time availability (`.amazonq/rules/ProjectObjective.md:25`) | **Data and persistence only.** Weekly ranges have a model and repository, and startup registers the model for migration. The repository is absent from composition. There are no explicit break or date-specific time-off models and no available-slot calculation or API. `internal/core/domain/appointment/appointment.go:19`, `internal/adapters/repositories/appointment.go:39`, `cmd/api/main.go:25`, `:37`, `internal/core/services/booking_service.go:23`. |
| Booking intervals, buffers, and cancellation rules (`.amazonq/rules/ProjectObjective.md:35`) | **Missing.** Booking parses a timestamp and performs a direct insert. There is no rule evaluation, overlap check, or cancellation workflow. `internal/core/services/booking_service.go:23`, `internal/adapters/repositories/appointment.go:17`, `internal/core/domain/appointment/repository.go:8`. |
| Customer chooses service, professional, and slot (`.amazonq/rules/ProjectObjective.md:49`) | **Partial API.** Booking accepts service and client IDs plus a start time. It leaves professional ID and end time at their zero values and does not look up the service. Customer-facing service discovery, professional and slot selection, and a booking UI are absent. `internal/adapters/handlers/appointment_handler/dto.go:5`, `internal/core/services/booking_service.go:23`, `internal/core/domain/appointment/appointment.go:8`, `cmd/api/main.go:54`. |
| Customer history, upcoming bookings, rescheduling, and cancellation (`.amazonq/rules/ProjectObjective.md:57`) | **Partial API.** Client listing filters by client ID alone. There is no authenticated customer area, history/upcoming filter, reschedule endpoint, or cancellation endpoint. Professional lookup exists internally. `internal/adapters/repositories/appointment.go:27`, `internal/adapters/handlers/appointment_handler/appointment_handler.go:37`, `internal/core/services/booking_service.go:50`, `cmd/api/main.go:61`. |
| Identity and ownership for provider and customer operations (`.amazonq/rules/Endpoints.md:16`, `:19`, `:24`) | **Partial.** Login checks passwords with bcrypt. The token is an unpersisted UUID and validation always rejects it. The booking routes take caller-supplied client IDs and have no identity or ownership checks. `internal/core/services/auth_service.go:88`, `cmd/api/main.go:52`, `internal/adapters/handlers/appointment_handler/appointment_handler.go:21`, `:37`. |

## Conventions

| Convention | Evidence |
| --- | --- |
| Hexagonal layout with composition in `cmd/api`. | `.amazonq/rules/FoldersArch.md:3`, `cmd/api/main.go:37`. |
| Gin handles JSON and path parameters and passes request context into services. | `internal/adapters/handlers/appointment_handler/appointment_handler.go:21`, `:37`. |
| Domain repository calls accept a context. Current appointment adapter delegates to `DBClient` without forwarding it. | `internal/core/domain/appointment/repository.go:8`, `internal/adapters/repositories/appointment.go:17`, `internal/adapters/repositories/db_interface.go:4`. |
| Repository guidance includes objective, proposed endpoint, and architecture notes under `.amazonq/rules`. The active Harness DevKit standards are global in `~/.codex/AGENTS.md`. | `.amazonq/rules/ProjectObjective.md:1`, `.amazonq/rules/Endpoints.md:7`, `.amazonq/rules/FoldersArch.md:3`, `~/.codex/AGENTS.md:18`. |

## Extension points

| Existing seam | Current scope |
| --- | --- |
| Repository ports for users, companies, professionals, services, appointments, and availability. | `internal/core/domain/user/repository.go:9`, `internal/core/domain/service/repository.go:8`, `internal/core/domain/appointment/repository.go:8`. |
| Booking service constructor accepts appointment and service repositories. | `internal/core/services/booking_service.go:11`, `:16`. The service repository is stored and currently unused by the booking method at line 23. |
| Auth service port includes token validation. | `internal/core/domain/auth/repository.go:9`. Current implementation is a stub in `internal/core/services/auth_service.go:109`. |
| Database adapter selection and schema startup. | `internal/infra/database/factory.go:8` selects SQLite or PostgreSQL. `cmd/api/main.go:25` applies GORM auto-migration. |

## Contracts in force

| Surface | Existing contract |
| --- | --- |
| Registration and login | Roles are `client`, `company`, and `professional`. Registration returns HTTP 201, login returns HTTP 200 or 401 on login failure. `internal/core/services/auth_service.go:37`, `internal/adapters/handlers/auth_handler/auth_handler.go:35`, `:64`. |
| Booking request and response | The request takes `service_id`, `client_id`, and `start_time` (RFC3339). Success returns HTTP 200 with an appointment object. `internal/adapters/handlers/appointment_handler/dto.go:5`, `internal/core/services/booking_service.go:23`, `internal/adapters/handlers/appointment_handler/appointment_handler.go:21`. |
| Client listing | Current API uses `GET /appointments/:clientId`. The proposed API uses authenticated `GET /appointments`. `cmd/api/main.go:63`, `documentation/api.md:105`, `.amazonq/rules/Endpoints.md:24`. |
| Persistence | Appointment model includes `professional_id`, `end_time`, and `status`. Availability uses a weekday and start/end strings. Service duration is documented in minutes and the model maps professional IDs to `uuid[]`. `internal/core/domain/appointment/appointment.go:8`, `:19`, `.amazonq/rules/Endpoints.md:68`, `internal/core/domain/service/service.go:8`. |
| Database configuration | `DB_TYPE`, `DB_PATH`, and `DATABASE_URL` are read by the database factory. `internal/infra/database/factory.go:8`. |

## Test conventions

| Evidence | Current state |
| --- | --- |
| `documentation/testing.md:7` describes unit, repository, HTTP, and end-to-end test locations. | Repository scan found zero Go test files. The directory tree in the guide describes intended coverage. |
| `documentation/testing.md:86`, `:190`, `:513` show Go testing examples, HTTP tests with `httptest`, and table-driven cases. | These examples are documentation. `go test -mod=readonly ./...` exited successfully with all ten packages reporting no test files. |
| `cmd/api/main.go:19`, `:25`, `:74` connect to the database, apply migrations, and start the HTTP listener. | A startup smoke check with a temporary SQLite database reached route registration. The sandbox denied binding to port 8080, so HTTP behavior and PostgreSQL remain unverified. |
