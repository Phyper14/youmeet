# Codebase map — Live availability edits

Mapped December 16, 2026 against merged main `fd69f2f`. Scope is booking, provider authorization, schedule storage, startup migration, API contract, operator provisioning, and database tests. This map records the existing code, including the cutover requirements in the approved provider plan.

## Blast radius

16 surfaces, 29 executable Go call sites, 5 existing regression test files, one interface-only reference, two operator SQL paths, and one claims schema.

| Existing surface | Caller or contract | Current behavior |
| --- | --- | --- |
| Startup `run` | cmd/api/main.go:41 | Composes services after opening and migrating the database at cmd/api/main.go:51–80. |
| `migrate` | cmd/api/main.go:59, cmd/api/main_integration_test.go:48 | Auto-migrates application models before binding the HTTP listener. |
| `newRouter` | cmd/api/main.go:80, cmd/api/main_test.go:69,302,428,1133,1210,1749 | Three dependency parameters. The login fixture passes nil booking and provider services. |
| `NewBookingService` | cmd/api/main.go:71, cmd/api/main_test.go:857, internal/core/services/scheduling_test.go:89 | Production, router fixtures and one availability unit fixture build it. |
| `BookAppointment` | internal/adapters/handlers/appointment_handler/appointment_handler.go:68 | Maps domain conflicts after the booking service returns. |
| `loadSchedule` | internal/core/services/booking_service.go:50, internal/core/services/scheduling.go:141 | POST and customer GET share scheduling rules. |
| Offering lookup | internal/core/services/scheduling.go:45 | Reads independent owner and duration. |
| Professional lookup | internal/core/services/scheduling.go:53 | Denies affiliated profiles. |
| Weekly-hours lookup | internal/core/services/scheduling.go:60 | Reads the professional's shared schedule across all offerings. |
| Occupancy lookup | internal/core/services/scheduling.go:68 | Scheduled appointments include legacy rows without claims. |
| `ListAvailableSlots` | internal/adapters/handlers/appointment_handler/appointment_handler.go:171, internal/core/services/scheduling_test.go:124,138 | Enumerates UTC grid starts from its read snapshot. |
| `CreateAppointmentWithClaims` | internal/core/services/booking_service.go:67, internal/adapters/repositories/appointment_integration_test.go:56,76,84,90 | Concrete adapter opens a transaction after the service has read scheduling inputs. |
| `FindIndependentByUserID` | internal/core/services/provider_service.go:40 | Looks up a single independent profile from the authenticated account. |
| `CreateAvailability` | internal/core/domain/appointment/repository.go:19, internal/adapters/repositories/appointment.go:74 | Exposed by repository interface, no executable Go caller. |
| Operator INSERTs | documentation/api.md:114,130 | SQL writes directly to weekly availability on each engine. Documentation requires pausing bookings for those edits at documentation/api.md:103–106. |
| Claims schema | internal/core/domain/appointment/appointment.go:24–30 | Composite professional-and-UTC-bucket key. |

## Reusable symbols

| Location | Symbol and behavior |
| --- | --- |
| internal/adapters/handlers/auth_handler/auth_handler.go:139 | Professional context identifies the account. Role middleware and session deadline are in the same file. |
| internal/adapters/repositories/user.go:127 | Independent profile lookup rejects missing, duplicate and affiliated profiles. |
| internal/adapters/handlers/http_contract.go:25–92 | Shared 4 KiB bounded JSON, exact top-level keys, correlated redacted errors and SQLite busy or PostgreSQL temporary-error mapping. |
| internal/core/services/scheduling.go:74–111 | Weekday validation, exact minute parser and end-only midnight convention. |
| internal/core/services/scheduling.go:112–133 | A complete service fits in one window and must avoid half-open occupied intervals. |
| internal/adapters/repositories/appointment.go:21–43,85–100 | Atomic claim short-count rollback and engine-specific occupied interval reads. |
| internal/infra/database/gorm_client.go:41–74 | Context-bound transactions and parameterized insert with a configurable conflict update. |

## Prior art

| Location | Existing pattern |
| --- | --- |
| internal/adapters/repositories/service.go:106–132 | Owner-scoped metadata update and transactional read-back. The update covers name, description and price. |
| docs/plans/provider-service-management/plan.md:140–149 | Approved prerequisite describes a guard-first transaction, paused cutover, UTC hours, and both race orderings. |
| cmd/api/main_integration_test.go:138–193 | Legacy unclaimed overlap and SQLite write-contention regression tests. |

## Conventions

| Location | Convention |
| --- | --- |
| cmd/api/main.go:63–80,150–159 | Composition in main and role-specific middleware per route. |
| internal/core/services/booking_service.go:48–68 | Core decides scheduling and wraps storage errors. |
| internal/adapters/repositories/appointment.go:78–100 | Bound SQL parameters and contexts propagate through repository I/O. |
| internal/adapters/handlers/http_contract.go:73–92 | Storage details stay out of responses and structured failure logs. |

## Extension points

| Location | Existing seam |
| --- | --- |
| internal/adapters/repositories/db_interface.go:6–21 | Shared persistence port exposes scoped queries, transactions, deletes and updates. |
| internal/core/domain/appointment/repository.go:10–21 | Booking and availability repository contracts. |
| cmd/api/main.go:83–94 | Additive schema startup entry point. |
| .github/ci/openapi.py:15–56 | Compares Swagger annotations against OpenAPI. |
| .github/workflows/release-checks.yml:106–155 | Tagged race/coverage, repeated two-engine tests and plan sensors. |

## Contracts in force

| Location | Existing contract |
| --- | --- |
| api-spec.yaml:73–150, internal/core/services/scheduling.go:32–43 | Customer booking and availability contract, future UTC quarter-hour starts, 14 calendar days, and typed booking errors. |
| api-spec.yaml:178–261 | Professional service management routes do not edit duration, ownership or hours. |
| internal/core/domain/appointment/appointment.go:32–39 | Weekly rows are UTC weekday and minute strings keyed by professional. |
| internal/infra/database/sqlite_client.go:25–37 | SQLite write contention has a 250 ms busy timeout and a single connection for in-memory databases. |
| cmd/api/main.go:96–120 | HTTP and graceful shutdown timeouts. |

## Test conventions

| Location | Evidence |
| --- | --- |
| cmd/api/main_integration_test.go:29–64 | Two independent pools, isolated SQLite file or PostgreSQL schema, and a deterministic channel barrier at transaction entry. |
| cmd/api/main_test.go:997–1044 | Fixed UTC clock, real router, durable appointment and claim assertions. |
| internal/core/services/scheduling_test.go:89–138 | Availability core tests exercise deterministic windows. |
| internal/adapters/repositories/appointment_integration_test.go:56–90 | Both engines prove overlapping and injected claim failures roll back the appointment. |
| internal/infra/database/gorm_client_integration_test.go:32–99 | Both-engine tests capture executed SQL. |
