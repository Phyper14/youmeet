# Plan — Deepen the booking module

Status: approved · Branch: `feat/first-booking` (planning workspace) · Baseline: `7fc5269` · Language: Go 1.26.12, Gin 1.9.1, GORM 1.30.3 · Tier: Backend · Depth: Full because this work touches a concurrent write entry point.

Gates: the existing [Release checks workflow](../../../.github/workflows/release-checks.yml) is the integration reference. Locally run gofmt, vet, golangci-lint, build, module verification, govulncheck, DevKit duplication and spec/falsification checks, and the tagged race suite with PostgreSQL and SQLite. Enforce 85% statement coverage. Check the unchanged OpenAPI with Spectral. The release overlap step requires five passes each for concurrent and legacy overlap on each engine.

## Goal

Strengthen the existing modular monolith through a small, behavior-preserving increment. Give the booking grid one owner in core and remove positional identity arguments from the booking call. This provides a stable seam for the provider self-service design and protects the endpoint contract and the current database invariant while the architecture evolves.

## Requirements & ACs

- **AC1** — With a valid customer token and a valid UUID pair that does not identify the same offering, a canonical but off-grid UTC start receives `400 invalid_request` and an on-grid future start receives `404 offering_not_found`. Neither request creates an appointment or claim.
- **AC2** — The shared 15-minute alignment predicate accepts the four quarter-hour instants in an hour and rejects off-grid seconds, minutes, and subsecond instants. The canonical UTC wire format, availability rule, and claim stride retain their current semantics. A 17-minute stored offering still returns 404. The existing 15 and 480 integer bounds stay as written.
- **AC3** — A valid booking persists the customer from the session, the requested professional and service, and the correct interval. An overlapping pair of writes continues to yield a single appointment and its complete claims on each supported engine.
- **SEC-1** — Booking still requires a customer bearer session and rejects a supplied `client_id`. Appointment listing requires the matching customer. Authentication, authorization and input rejections expose only existing typed errors and create no booking state. Temporary storage failures still return a sanitized 503 with the request ID and no replay. An ambiguous commit result is reconciled through the existing owner list.

## Out of scope

Provider editing endpoints, company membership or authorization changes, schedule revisions and concurrent configuration writes, local calendars, rescheduling, cancellation, versioned migrations, database model or package moves, API changes, and new dependencies. These are separate milestones. The current operator booking pause still applies.

## Codebase context

Map: [booking architecture codebase map](codebase-map.md), verified against `7fc5269`.

Blast radius: 4 existing symbols to edit · 6 direct Go calls or route bindings · 1 indirect HTTP test helper · 4 internal rule or wire consumers · 3 test files · 2 HTTP operations and 1 database invariant.

| Changed symbol | Callers | Second-order risk | Verdict |
| --- | --- | --- | --- |
| HTTP `Handler.BookAppointment` (`internal/adapters/handlers/appointment_handler/appointment_handler.go:46`) | Router at `cmd/api/main.go:147`, via the real router in `cmd/api/main_test.go:1008` | Moving grid rejection after lookup changes `400` to `404` or `409`. | Change the predicate call and command construction only. |
| `bookableSchedule.allows` (`internal/core/services/scheduling.go:104`) | `booking_service.go:47`, `scheduling.go:139` | Holding a stale clock value would admit elapsed starts. Changing the stride would affect reservation claims. | Preserve the current clock reads and interval policy. |
| `BookingService.loadSchedule` (`internal/core/services/scheduling.go:40`) | `booking_service.go:42` and `scheduling.go:132` | Duration validation affects both eligibility paths. | Replace the modulus divisor only and preserve both raw integer bounds. |
| `BookingService.BookAppointment` (`internal/core/services/booking_service.go:36`) | One direct production caller at `appointment_handler.go:69` | A field mapping error could select the wrong actor or offering. | Replace the positional call atomically with the only caller. |
| Wire and database readers | `api-spec.yaml:67,102,202,259` and `internal/adapters/repositories/appointment.go:21` | Older clients and appointments must keep working. | Contract and schema stay intact. |

## Reuse Map

| Planned component | Decision | Evidence |
| --- | --- | --- |
| Booking grid | `extend:` existing grid and `allows` | `internal/core/services/scheduling.go:17,104` owns slot enumeration and alignment. |
| HTTP booking adapter | `extend:` existing handler | `internal/adapters/handlers/appointment_handler/appointment_handler.go:46` already owns lexical validation and HTTP errors. |
| Booking command | `extend:` existing use case with a named input | `internal/core/services/booking_service.go:36` is the sole use case. Named argument pattern exists at `internal/core/domain/auth/auth.go:31`. |
| Persistence | `reuse:` claim transaction and existing ports | `internal/adapters/repositories/appointment.go:21` already enforces rollback and uniqueness. |
| Auth and ownership | `reuse:` session middleware, customer context, and list check | `internal/adapters/handlers/auth_handler/auth_handler.go:125,130` and `internal/adapters/handlers/appointment_handler/appointment_handler.go:100`. |
| Regression fixtures | `extend:` existing router and scheduling test files, reuse both tagged suites | `cmd/api/main_test.go:1079`, `internal/core/services/scheduling_test.go:59`, `cmd/api/main_integration_test.go:64,136`. |

## Design

### Context

Retain one Go deployment and the existing SQL adapters. Keep the HTTP layer responsible for parsing and the core responsible for time policy. Frontend rendering and orchestration stay outside this change. There is no BFF in this flow.

### Technology decisions

| Component | Choice | Version | Rationale | Rejected alternative |
| --- | --- | --- | --- | --- |
| Runtime and HTTP | Existing Go and Gin | 1.26.12 / 1.9.1 | Same runtime, OpenAPI and middleware. | Router or framework replacement would widen verification. |
| Persistence | Existing GORM adapter, PostgreSQL and SQLite | GORM 1.30.3 · PostgreSQL 16.16 in CI · SQLite via go-sqlite3 1.14.22 | Keeps one reservation transaction with proven two-engine behavior. | Separate services or persistence rewrite would add interfaces before provider operations need them. |

### Security architecture

Untrusted input enters the existing Gin handler after current customer-session validation. The authenticated customer comes from request context. Keep SQL, secrets configuration, log redaction and storage error mapping in the existing code.

| Risk | Retained control and evidence |
| --- | --- |
| A01 Broken Access Control | Customer token, strict fields, matching owner list. Existing auth and owner tests plus SEC-1. |
| A02 Security Misconfiguration | Existing proxy, cache and body-bound configuration. Existing release and endpoint regression tests. |
| A03 Software Supply Chain Failures | Existing pins and module verification. |
| A04 Cryptographic Failures | Existing session storage and password hashing. Existing durable-session and login tests. |
| A05 Injection | Existing strict JSON, canonical UUID and time checks, and bound queries. AC1, SEC-1 and release tests. |
| A06 Insecure Design | Database claims remain authoritative. AC3. |
| A07 Authentication Failures | Preserve existing session parsing, expiry and role check. SEC-1. |
| A08 Software or Data Integrity Failures | Keep the appointment and claims atomic. AC3 and the existing partial-claim rollback test. |
| A09 Security Logging and Monitoring Failures | Keep existing request IDs and redaction. Existing HTTP storage error tests. |
| A10 Mishandling of Exceptional Conditions | Preserve `400`, `404`, `409` and temporary-storage behavior. AC1 and the existing storage error tests. |

### Component design

- **Booking grid.** Add `func IsBookingGridStart(start time.Time) bool` to existing `internal/core/services/scheduling.go`. Implement it with the existing `bookingGrid` and `start.Equal(start.Truncate(bookingGrid))`. Call it from `allows` and the HTTP adapter. Keep raw duration bounds at 15 and 480 before conversion. Derive only the divisibility step from `int(bookingGrid / time.Minute)`. Availability and claim loops keep using `bookingGrid`.
- **HTTP booking adapter.** Keep the current `time.Parse` and format round-trip. Check UUID validity, parse result, canonical round-trip and grid alignment before the service call, in the same order. Leave the login, authorization, error, response and listing paths in place.
- **Booking command.** Define `BookAppointmentInput` in `booking_service.go` and update `func (s *BookingService) BookAppointment(ctx context.Context, input BookAppointmentInput) (*appointment.Appointment, error)`. The handler populates a keyed literal. Within the method, use inputs at the same points as before and retain UTC normalization. Exactly one caller migrates with it.
- **Persistence and auth.** Reuse the current interfaces. No new repository port, transaction, validation middleware or request context key. The existing race and auth tests remain the test seams.

### Data model

| Type | Fields | Purpose |
| --- | --- | --- |
| `services.BookAppointmentInput` | `ClientID uuid.UUID`, `ProfessionalID uuid.UUID`, `ServiceID uuid.UUID`, `Start time.Time` | Carries the normalized adapter inputs to the use case. No serialization or ORM tags. |
| Existing appointment and claims | Same fields, index and transaction | No data migration. |

### API contracts

| Method | Route | operationId | Request and response |
| --- | --- | --- | --- |
| POST | `/appointments` | `bookAppointment` | Existing bearer session, request fields, response and errors. |
| GET | `/professionals/{professionalId}/services/{serviceId}/availability` | `listAvailableSlots` | Existing date query, sorted UTC starts and offering errors. |
| GET | `/appointments/{clientId}` | `listCustomerAppointments` | Existing owner check, empty array and no-store behavior. |

`api-spec.yaml` remains the contract. No endpoint or schema revision is proposed.

### Data flow

```mermaid
flowchart LR
  Router[Existing Gin router] --> Auth[Customer session middleware]
  Auth --> Handler[Booking handler and lexical validation]
  Handler --> Grid[Core booking grid]
  Handler --> Booking[BookingService with named input]
  Booking --> Grid
  Booking --> Repo[Appointment repository]
  Repo --> DB[SQLite or PostgreSQL atomic claims]
```

```mermaid
sequenceDiagram
  participant C as Customer
  participant H as Booking handler
  participant B as Core booking
  participant R as Appointment repository
  C->>H: POST appointment with customer session
  H->>H: Parse and validate canonical UTC start
  H->>B: Check alignment and invoke booking with named fields
  B->>B: Read schedule, recheck clock and interval
  B->>R: Write appointment and claims atomically
  R-->>B: Persisted appointment
  H-->>C: HTTP 201
```

### Edge cases and error handling

| Scenario | Expected result | Logging and retry |
| --- | --- | --- |
| Off-grid canonical timestamp for mismatched offering | `400 invalid_request` before lookup. | Existing 4xx behavior. |
| On-grid timestamp for mismatched offering | `404 offering_not_found`. | Existing 4xx behavior. |
| Elapsed or occupied start within the horizon | `409 slot_unavailable`. | Existing 4xx behavior. |
| Concurrent overlap | One `201`, one `409`, one appointment and its complete claims, assuming available storage. | No automatic retry. |
| Invalid session, non-customer or foreign owner | Existing `401` with challenge or `403` as appropriate. | Existing redaction and status mapping. |
| Database contention or unavailability | Existing sanitized `503` with request ID, no internal details. | Existing logging and no automatic replay. |

### Observability and performance

No new metrics, network calls, cache, goroutines, logs, database queries or timeouts. Same database instrumentation and timeout ownership. Grid predicate is constant time and the scheduling loop continues to consider the same candidates.

### Decisions (ADRs)

| Decision | Chosen | Rejected alternative and consequence |
| --- | --- | --- |
| Deployment | Evolve the modular monolith in place. | Splitting booking and scheduling would add process coordination to the current transactional path. |
| Grid ownership | Existing Go core scheduling module. | Generating the runtime rule from OpenAPI would make core depend on the wire specification. The unchanged contract remains a compatibility check. |
| Booking interface | Keyed command fields and one migrated caller. | Separate UUID wrappers add conversions here. Parallel methods would leave a second entry point with one caller to migrate. |
| Sequence | Characterize first, then share the grid, then migrate the booking call. | Combining the changes would make any wire regression harder to isolate. |

## Existing behaviour

| Behaviour | Evidence | Disposition |
| --- | --- | --- |
| Session-derived identity, canonical input, error precedence and owner check | `internal/adapters/handlers/appointment_handler/appointment_handler.go:46,100` | Preserve. |
| 15–480 minute services, half-open intervals, UTC date window and fresh clock | `internal/core/services/scheduling.go:31,45,104`, `internal/core/services/booking_service.go:46` | Preserve. |
| Atomic reservation, legacy collision handling and database-specific transient errors | `internal/adapters/repositories/appointment.go:21,86`, `cmd/api/main_integration_test.go:64,136,164` | Preserve. |

## Test Case table

Existing named tests below are explicitly reused unless an extension is named. Characterization starts green on the current implementation. Falsification uses isolated copies and restores each break.

| Test Name | Input / Precondition | Expected Observable Result | AC | Why It Matters | Falsified By |
| --- | --- | --- | --- | --- | --- |
| TestRouter_RejectsLegacyAndInvalidBookingRequests | Extend the existing matrix with the same mismatched professional UUID and service using `09:01:00Z` and `09:00:00Z`. Preserve existing auth, forbidden fields, past and expired-clock fixtures. | New cases return 400 / 404 with `invalid_request` / `offering_not_found`. Existing cases and absence of booking rows remain green, including the elapsed-start case returning 409. | AC1, SEC-1 | Invalid time must not disclose offering eligibility or create a booking. | In an isolated baseline remove only the minute-modulus check. The new 400 case becomes 404. |
| TestRouter_ProtectsCustomerList | Reuse current owner, foreign owner, invalid path, non-customer and anonymous cases. | Existing 200 / 403 / 400 / 401 cases and no data in foreign-owner response. | SEC-1 | Customer identity cannot be supplied by another account. | Remove the owner mismatch check and observe foreign-owner status change. |
| TestIsBookingGridStart_PreservesQuarterHourAlignment | Literal UTC instants 09:00, 09:15, 09:30, 09:45, 09:01, 09:15:01 and 09:15 with 1 nanosecond. | First four align. Last three do not. | AC2 | Catch grid drift and fractional starts. | Return true for each start or change the grid constant to 30 minutes. |
| TestBookingService_EnumeratesWorkingStarts | Reuse existing UTC daily and legacy fixtures. | Exact existing sorted quarter-hour starts including the half-open and midnight cases. | AC2 | Protects actual slot enumeration as validation is shared. | Change the enumeration step to 30 minutes alone and observe exact starts fail. |
| TestRouter_ListsOnlyBookableOfferings | Reuse existing eligible fixture, unconfigured and mismatched cases, and the 17-minute duration fixture. | The 17-minute offering returns 404 and the valid fixture returns the existing slot list. | AC2 | Prevents drift between duration eligibility and the shared grid. | Remove only the duration modulus guard in `loadSchedule` and observe the 17-minute fixture return 200 instead of 404. |
| TestRouter_BooksAndListsOwnedAppointment | Extend the existing fixture with distinct customer, professional and service IDs, a selected UTC start, and a 30-minute offering. Compare the owner-list appointment fields with fixture IDs, the chosen start and start plus 30 minutes. | HTTP 201 with the three IDs and exact interval. Owner GET reads the same appointment ID, all three IDs and both timestamps from storage. One booking and two claims persist. | AC3, SEC-1 | Verifies keyed mapping and persisted fields independently of the creation reply. | Swap the keyed service and professional values to break the 201 assertion. Independently zero the first listed appointment’s professional ID after its repository query to break the new GET assertion. |
| TestRouter_PreventsOverlappingBookings | Reuse the synchronized two-pool suite on SQLite and PostgreSQL. | One HTTP 201 and one 409, one appointment with two claims before the suite’s adjacent/provider cases. An identical retry returns 409. | AC3 | Preserves cross-instance and cross-service overlap protection. | Bypass the partial-claim count check in isolation and observe the existing race assertion fail. |
| TestRouter_HandlesBookingStorageErrors | Reuse injected temporary and unexpected storage errors on the booking path. | Temporary failures return sanitized 503, the same request ID appears in the structured log, and no appointment or claim is persisted. Unexpected failure remains 500. | SEC-1 | A storage failure must preserve the public exception contract and prevent partial booking state. | Change only the retryable booking storage mapping from 503 to 500 in the shared HTTP error helper, in isolation. |

## Tasks

| ID | Task | Files | Test rows | Language | Tier | Depends on |
| --- | --- | --- | --- | --- | --- | --- |
| T1 | Pin HTTP input precedence on the baseline. Test-only, about 10 added lines. | `cmd/api/main_test.go` | TestRouter_RejectsLegacyAndInvalidBookingRequests, TestRouter_ProtectsCustomerList | Go 1.26.12 | Backend | none |
| T2 | Share core grid alignment between wire and schedule validation. Derive the duration divisor from the grid while preserving raw bounds. About 20 production lines. | `internal/core/services/scheduling.go`, `internal/core/services/scheduling_test.go`, `internal/adapters/handlers/appointment_handler/appointment_handler.go` | TestIsBookingGridStart_PreservesQuarterHourAlignment, TestBookingService_EnumeratesWorkingStarts, TestRouter_ListsOnlyBookableOfferings | Go 1.26.12 | Backend | T1 |
| T3 | Replace positional booking IDs with keyed input at the use case and the sole caller. About 25 production lines. | `internal/core/services/booking_service.go`, `internal/adapters/handlers/appointment_handler/appointment_handler.go`, `cmd/api/main_test.go` | TestRouter_BooksAndListsOwnedAppointment, TestRouter_PreventsOverlappingBookings, TestRouter_HandlesBookingStorageErrors | Go 1.26.12 | Backend | T2 |

Re-run T1’s HTTP cases after T2 and T3. Keep existing availability, storage, fuzz and legacy overlap checks in the final gate. Treat reused cases as regression and falsification evidence, with no duplicate test implementations.

Record proof for these rows in `docs/plans/booking-architecture/evidence.md` during implementation. Run the architecture plan sensors from the repository root with the installed DevKit. Existing GitHub Actions continues to check first-booking plan evidence and run all Go tests. The new plan proof is checked locally as part of this increment:

```bash
devkit="$HOME/.agents/harness-devkit/scripts/verify"
plan=docs/plans/booking-architecture/plan.md
mapfile -t tests < <(rg --files cmd internal -g '*_test.go')
bash "$devkit/spec-coverage.sh" "$plan" "${tests[@]}"
bash "$devkit/falsification.sh" docs/plans/booking-architecture/evidence.md "$plan"
```

T3 also owns the existing occupied-slot retry assertion in the concurrent test. The T1 prior happy and negative cases run before and after each implementation task.

### New files

No new source or test files. The implementation records its verification in the new plan-local `evidence.md` described below.

## Later architecture milestones

These are sequencing decisions and prerequisites, outside this plan’s implementation task table.

| Milestone | Design to settle before implementation | Exit evidence |
| --- | --- | --- |
| Provider-owned services | Independent-provider actor and profile mapping, owner-scoped edits, preserved customer access checks, and an explicit OpenAPI contract. | Owner can update their own service. Foreign actors cannot access or mutate it. |
| Safe live configuration | Define which edit-versus-reservation outcome is allowed, how revision or transaction consistency is enforced on both databases, and the behavior for existing appointments. Introduce the consistency mechanism before enabling booking-relevant edits during live traffic. | A two-connection race proves stale configuration cannot authorize a new booking and overlapping claims still cannot persist. |
| Calendars and appointment lifecycle | Define named time zones and date exceptions, then specify cancellation and reschedule transitions and atomic claim release/replacement. | Daylight-saving and transition tests cover both databases, adjacent times, and competing requests. |
| Company rollout | Add versioned migration ownership before the first staged schema backfill. Design explicit membership and service eligibility independently of the legacy array. | Upgrade fixtures retain bookings and claims. Tenant isolation tests protect staff and service mutations. |

## Open questions

None for the scoped prefactor. The user approved T1–T3 on December 14, 2026. The later milestones have separate design gates.

## Review log

- December 14, 2026 · Round 1, 7.5/10. Added the loader and exact callers, duration and 503 evidence, repository-backed field assertions, architecture-specific evidence commands, and the ambiguous-commit distinction.
- December 14, 2026 · Round 2, 9.0/10, PLAN APPROVED by the independent reviewer. All blocking findings closed. Clarified the evidence artifact and occupied-retry assertion. Human approval pending.
- Baseline check passed for the existing HTTP validation, authorization, offering, booking, storage-error and scheduling tests. The proposed assertions and code changes remain implementation work.

- December 14, 2026 · User approved T1–T3 and requested uncommitted implementation with verification on both engines.
