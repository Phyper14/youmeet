# Codebase map — Provider service management

Mapped December 15, 2026 · Baseline `02ddfe04926edc868edaddd77a69b5a4d43dffc2` (merged `origin/main`). Scope: auth, professional profiles, service storage, booking, availability, HTTP contracts, CI.

## Blast radius

| Symbol or surface | Existing callers and effects |
| --- | --- |
| `newRouter`, `cmd/api/main.go:124` | Production call at `:76`. Test calls at `cmd/api/main_test.go:66,299,425,1129`; the restart test intentionally passes a nil booking service. |
| `RequireCustomer`, `internal/adapters/handlers/auth_handler/auth_handler.go:130` | Three route bindings at `cmd/api/main.go:147–149`. Role check and credential handling live together. Customer context read at `internal/adapters/handlers/appointment_handler/appointment_handler.go:49,112`. |
| `ValidateToken`, `internal/core/services/auth_service.go:108–135` | One production call in middleware at `auth_handler.go:144` and one direct test call at `cmd/api/main_test.go:324`. Resolves session digest and current account. |
| `GetProfessionalByUserID`, `internal/adapters/repositories/user.go:115–119` | Zero callers. First-only read with no request context; `Professional.UserID` is required without uniqueness at `internal/core/domain/user/user.go:27`. |
| `CreateService/GetServiceByID/ListServices`, `internal/adapters/repositories/service.go:21–35` | Zero production callers. Generic unscoped CRUD omits request context. |
| `GetBookableService`, `internal/adapters/repositories/service.go:41` | One production caller at `internal/core/services/scheduling.go:41`; uses a scalar read. |
| `DBClient`, `internal/adapters/repositories/db_interface.go:6` | Shared by repositories. Concrete adapter checked at `internal/infra/database/gorm_client.go:21`. Existing test doubles embed it, for example `cmd/api/main_integration_test.go:51` and `internal/adapters/repositories/appointment_integration_test.go:20`. |
| `BookingService.loadSchedule`, `internal/core/services/scheduling.go:40` | Booking and availability call it at `booking_service.go:50` and `scheduling.go:137`. Claim transaction starts later at `internal/adapters/repositories/appointment.go:30`. |
| UUID parser, `internal/adapters/handlers/appointment_handler/appointment_handler.go:189` | Five callers in the same file at `:60,61,107,160,161`. |
| `DecodeJSON`, `internal/adapters/handlers/http_contract.go:32` | Existing direct calls at `auth_handler.go:40,103` and `appointment_handler.go:55`, and fuzz helper at `internal/adapters/handlers/http_contract_test.go:96`. New provider writes add two calls. |
| HTTP and CI | Seven existing operations at `api-spec.yaml:1–175`. Swagger route/status/security checks at `.github/ci/openapi.py:15–35`; generated cases use a client token at `:63–71`. Existing plan sensors target first booking at `.github/workflows/release-checks.yml:144–150`. |

Measured compatibility surfaces: 5 router callers, 3 existing customer bindings, 5 existing UUID parser callers, and 1 existing booking projection caller. Token validation has one production caller and one direct test caller. Shared JSON decoding has three existing production callers and one test-helper caller. Two calls to the schedule loader are relevant to the future live-edit decision. The proposed increment adds three HTTP operations, with zero changes to the database schema.

## Reusable symbols

| Evidence | Current behavior |
| --- | --- |
| `internal/core/services/auth_service.go:108–135` | Session lookup and current account role. |
| `internal/adapters/handlers/http_contract.go:24–64,67–86` | Strict 4 KiB JSON, error envelopes, request IDs, storage redaction. |
| `internal/adapters/repositories/user.go:46–65` | Atomic user and role-profile registration. |
| `internal/core/domain/service/service.go:10–18,23–28` | Service and scalar booking projection. Price is numeric and has no currency metadata. |
| `internal/core/services/scheduling.go:17,45–46,105` | Core grid and duration rules. |
| `internal/infra/database/gorm_client.go:41–73` | Context-bound transactions and conflict-aware writes with affected rows. |

## Prior art

| Evidence | Example |
| --- | --- |
| `internal/adapters/handlers/appointment_handler/appointment_handler.go:100–129` | Protected owner list, no-store, and empty array. |
| `internal/adapters/repositories/appointment.go:21–43` | Atomic reservation and rollback on a partial claims batch. |
| `documentation/api.md:74–85` | Operator provisions weekly hours. The runbook pauses booking writes during configuration changes. |

## Conventions

| Evidence | Convention |
| --- | --- |
| `cmd/api/main.go:62–76` | Compose injected Go services and adapters in the entry point. |
| `internal/adapters/repositories/appointment.go:53–55` | Parameterized queries with request context. |
| `internal/core/services/booking_service.go:27–32` | Named command fields prevent identity swaps. |
| `internal/adapters/handlers/appointment_handler/appointment_handler.go:69–83` | Map domain errors in the HTTP adapter. |

## Extension points

| Evidence | Seam |
| --- | --- |
| `internal/adapters/handlers/auth_handler/auth_handler.go:130–161` | Common bearer parsing and session validation can back a professional role wrapper. |
| `internal/infra/database/gorm_client.go:95–105` | Scoped queries. Bounded sorted reads and field updates are absent. |
| `internal/core/services/scheduling.go:40–68` | Configuration reads precede the transaction. This is the future revalidation seam. |
| `internal/adapters/repositories/appointment.go:34` and `internal/core/domain/appointment/appointment.go:23–30` | Final overlap guarantee remains the unique claim constraint. |

## Contracts in force

| Evidence | Contract |
| --- | --- |
| `internal/core/domain/user/user.go:25–32` | Session user UUID differs from profile UUID. Independent means `company_id IS NULL`. |
| `internal/core/services/scheduling.go:45–54` | Matching independent owner and a valid duration make an offering eligible. |
| `internal/core/domain/service/service.go:15–17` | Existing numeric price and legacy `professional_ids` remain separate from owner. |
| `internal/infra/database/sqlite_client.go:24–25` | SQLite busy timeout is 250 ms. The pinned SQLite GORM adapter drops row-lock clauses at `gorm.io/driver/sqlite@v1.6.0/sqlite.go:125–130`. |
| `cmd/api/main.go:58,79–89` | Startup auto-migrates. There is no versioned production migration runner. |

## Test conventions

| Evidence | Test seam |
| --- | --- |
| `cmd/api/main_test.go:46–86,513` | Real Gin, SQLite fixtures, typed security outcomes. |
| `cmd/api/main_integration_test.go:26–64` | Independent pools and a barrier before the booking transaction. A barrier after obtaining a future guard would change what this test proves. |
| `internal/testsupport/postgres.go:16–56` | Unique private schema per PostgreSQL test. |
| `internal/infra/database/gorm_client_integration_test.go:28–105` | Both databases, rollback and observable rows. |
