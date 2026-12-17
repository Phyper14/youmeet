# Plan — Safe live availability edits

Status: approved · Branch: codex/live-availability-edits · Baseline: merged main fd69f2f · Language: Go 1.26.12 plus existing Python CI tooling · Tier: Backend · Depth: Full

Gates: existing release workflow, provider and customer HTTP contracts, upgrade and race tests on SQLite and PostgreSQL 16, 85% tagged coverage, DevKit spec and falsification sensors, and cutover checks. The OpenAPI changes were approved on December 16, 2026.

## Goal

An authenticated independent professional can view and replace their own recurring UTC working hours while bookings are live. A committed edit affects subsequent booking decisions. Existing appointments still stand, even when the edit puts them outside working hours.

## Requirements & ACs

- **AC1** — GET returns only the caller's weekly windows and revision. PUT atomically replaces the entire week using the revision the caller read. Both return the stored representation with `Cache-Control: no-store`. Empty weeks are represented as `[]`. A stale revision returns typed 409 `schedule_revision_conflict`.
- **AC2** — A booking that wins access to the schedule checks the previous hours and can commit. An edit that wins forces the next booking to read current hours and return 409 `slot_unavailable` for a future, in-horizon start it removed. The customer availability GET remains advisory.
- **AC3** — Replacing or clearing hours keeps every existing appointment and claim intact. Future booking checks still block overlap with confirmed appointments, including legacy rows without claims. The bucket uniqueness constraint remains in force.
- **AC4** — SQLite and PostgreSQL upgrades preserve existing rows. The new routes ship disabled. Enable only after the guard-aware booking writer is deployed everywhere and bypass writers are retired. Rollback disables edit routes and retains guard-aware booking, or pauses booking before an old writer can return.
- **SEC-1** — Reuse professional bearer auth. Missing or invalid sessions return 401 with Bearer challenge. Ineligible roles or profiles return 403. Identity, scope and revision are server-resolved within the approved ownership model. Client JSON cannot select another owner.
- **SEC-2** — Within the existing 4 KiB cap, reject malformed, missing, null, unknown and duplicate fields at both object levels. Reject invalid weekdays, times, overlaps and more than 28 windows with typed 400. Valid minute-level hours remain supported.
- **SEC-3** — A failed edit rolls back hours and revision together. A lock or deadline failure returns the existing sanitized 503 with a request ID and no application replay. Errors with uncertain commit status are reconciled by rereading before a new edit.

## Out of scope

Date overrides, local time and daylight saving time, overnight intervals, company scheduling, UI, cancellation, rescheduling, service duration changes, archiving, ownership transfer, concurrent operator profile reassignment and a generic migration framework.

## Codebase context

[Codebase map](codebase-map.md). The current split is at `booking_service.go:50` and `repositories/appointment.go:30`. Schedule reads precede the claim transaction. Production, customer fixtures, booking error wrappers and claim rollback tests must move together. The existing customer availability GET and metadata endpoints preserve their wire contracts.

## Reuse Map

| Component | Decision | Evidence |
| --- | --- | --- |
| Guard and migration | Extend startup schema and conflict upsert | cmd/api/main.go:83, internal/infra/database/gorm_client.go:45–74. A new table supplies one stable lock key and a schedule revision. |
| Guarded booking | Extend booking and reuse the scheduling and claim rules | internal/core/services/booking_service.go:44, internal/core/services/scheduling.go:44–72, internal/adapters/repositories/appointment.go:21–43. Move when and where those operations execute. |
| Weekly schedule store | Extend the availability repository | internal/adapters/repositories/appointment.go:66–83. Replace scoped hours and publish their revision within one transaction. |
| Weekly schedule rules | Extend existing weekday and minute parsing | internal/core/services/scheduling.go:74–106. Keep booking grid and full-window checks in scheduling. |
| Provider endpoints | Reuse professional auth and independent profile lookup, extend provider transport | internal/adapters/handlers/auth_handler/auth_handler.go:139–178, internal/core/services/provider_service.go:39–47. Add availability-specific handlers and DTOs alongside existing provider handlers. |
| Contract and release proof | Extend existing two-engine harness, CI probes and rollout docs | cmd/api/main_integration_test.go:29–64, .github/ci/openapi.py:15–56, .github/workflows/release-checks.yml:106–155, documentation/api.md:97–135. |

## Design

### Context

One authoritative schedule per independent professional, shared by all their services. Domain rules belong in core, Gin owns HTTP and validation shape, and the database adapter owns locking and transaction boundaries.

### Technology decisions

| Area | Choice | Rationale |
| --- | --- | --- |
| HTTP | Existing Go, Gin and OpenAPI 3.1 | Add two separately gated routes and retain customer and service management contracts. |
| Storage | Existing GORM pins, SQLite and PostgreSQL 16 | Same guard upsert on both engines, with explicit PostgreSQL transaction isolation and existing SQLite write serialization. |
| Test | Existing Go integration infrastructure and pinned Python/Schemathesis | Exercise actual SQL from independent pools and assert stored rows after every race. |

### Security architecture

The bearer account comes from professional middleware. Resolve an independent profile before using its ID. PUT rechecks the same account-to-profile mapping with the transaction handle once the guard is held. Account and company affiliation changes remain outside the live feature and operator policy prohibits concurrent changes to that mapping. All SQL filters and values are bound. The edit endpoint takes no identifiers in the URL or body for selecting another owner.

| Risk | Control |
| --- | --- |
| A01 / A07 access and identity | Existing bearer verification, independent profile check, owner-scoped store and transaction recheck. |
| A02 / A03 configuration and supply chain | Default-off routes, strict boolean configuration, existing pinned tools and dependency gates. |
| A04 / A08 cryptography and integrity | Existing opaque sessions, random revision generation, atomic publication and preserved booking claim constraint. |
| A05 injection | Fixed tables and conflict columns, bound owner predicates and strict JSON keys. |
| A06 insecure design | Guard-first ordering, conditional edits and advisory customer reads. |
| A09 / A10 logging and failure | Correlated redacted errors, bounded lock waits and explicit client reconciliation following uncertain commit. |

### Components

1. **Guard and migration.** Add versioned additive startup step `repositories.MigrateProfessionalScheduleGuardV1(db DBClient) error` using the existing model migration mechanism. Startup invokes it after the existing models and before serving. Validate that repeated startup is idempotent and old application binaries ignore the new table. Add `DBClient.TransactionWithOptions(ctx context.Context, opts *sql.TxOptions, run func(DBClient) error) error` alongside current `Transaction`. Keep existing registration, sessions and metadata on their existing paths. Shared adapter helper `repositories.WithProfessionalScheduleWrite(ctx context.Context, db DBClient, professionalID uuid.UUID, run func(DBClient) error) error` begins a transaction and makes the guard upsert its first SQL statement after BEGIN. Upsert `(professional_id, revision)` with initial revision `0` and conflict target `professional_id`. Update only `professional_id = excluded.professional_id`, even when the guard row already exists, so it locks the row without changing the revision. Require one affected row. PostgreSQL explicitly uses `sql.LevelReadCommitted`. SQLite uses default transaction options and immediately takes the write path. Lock stays held through commit or rollback. A booking targeting an invalid profile or offering leaves no guard row behind because the transaction rolls back. Never delete guard rows as part of a request or rollback.
2. **Guarded booking.** Introduce `appointment.BookingScheduleStore.WithBooking(ctx context.Context, professionalID uuid.UUID, run func(appointment.BookingScheduleTx) error) error`. Its transaction port exposes the existing offering read, professional read, hours read, occupied interval read and appointment-and-claims creation signatures. `BookingService` receives this port in addition to its existing advisory readers. Refactor `loadSchedule` to accept a typed reader set so customer GET uses pool readers and POST uses only the scoped readers. Preserve the cheap UTC booking-date check before opening a transaction. After guard acquisition, recheck the horizon, then sample the clock again after schedule reads for start eligibility and the appointment timestamp. Update the expiry fixture at cmd/api/main_test.go:1104–1135 to advance the clock at the end of those reads, preserving its 409 result. Validate the whole start against offering, owner, working windows and occupancy before writing. Move claim insertion to a private helper taking the existing transaction handle. Remove public unguarded writes from the appointment and availability repository ports. Move the existing claim rollback test to the guarded adapter callback, preserving its asserted rows and fault trigger. The HTTP fixture's transaction and fault injection wrappers must implement the new options method. Claim-batch faults intercept claim inserts only, never the guard upsert. The database adapter captures the transaction handle in repository construction, so no request path can silently fall back to a pool or nested writer.
3. **Weekly store and core.** Add `appointment.WeeklyAvailabilityStore` with `ReadWeekly(ctx context.Context, professionalID uuid.UUID) (WeeklySchedule, error)` and `ReplaceWeekly(ctx context.Context, accountID, professionalID uuid.UUID, expected, nextRevision string, windows []WeeklyWindow) (WeeklySchedule, error)`. For GET read revision and windows using one transaction snapshot. PostgreSQL uses repeatable read and read-only options. SQLite uses a read transaction with its snapshot pinned by the revision query. If the guard row is absent, return revision `0`, including for an existing operator-provisioned week. Return validated stored windows in weekday and start order. For PUT resolve owner before parsing, validate and sort submitted windows, generate a UUID v4 revision, then call the guarded store, which assigns window IDs before opening the transaction. Recheck the account-to-profile mapping on the scoped handle, compare the stored revision, delete only that professional's rows, insert replacement rows, and update only that guard row's revision. Require one row affected on revision update. Any failed write rolls back all of it. Return the committed representation only after successful commit. A stale write returns `appointment.ErrScheduleRevisionConflict` and performs neither delete nor insert. Every successful replacement consumes its revision, including an identical replacement. Existing bookings and claims are outside the edit's write set.
4. **HTTP and rollout flag.** Add availability handler on `/professionals/me/availability`. The application gives it to the router only when `YOUMEET_LIVE_AVAILABILITY_EDITS=true`. Unset and `false` keep both methods absent. Other values fail startup. The application always uses guard-aware booking independently of flag state. Reuse the existing professional role and owner logic. Reuse the JSON decoder's exact-key scan for nested window objects by extracting the bytes-level object validation from the existing bounded decoder. Require at each level the exact named non-null fields before binding. Retain the existing 4 KiB cap and existing decoder behavior for all other routes. Keep new operations in a `ProviderAvailability` tag and enable them explicitly in the existing CI contract-runner environment. Use `--exclude-tag ProviderServices --exclude-tag ProviderAvailability` for the customer pass, and separate `--include-tag ProviderServices` and `--include-tag ProviderAvailability` passes with their own professional accounts. Keep all existing checks. Add operation-specific positive-data allowances for 400 and 409 on `replaceOwnWeeklyAvailability` using the existing Schemathesis configuration pattern, since structural generators cannot know prior revisions or interval relationships. Deterministic CI probes require GET 200, current-revision PUT 200, stale PUT 409 and final GET 200 with the committed windows.

### Data model

| Type | Fields and invariant |
| --- | --- |
| Guard storage row | `professional_schedule_guards` with `professional_id UUID PRIMARY KEY NOT NULL` and `revision TEXT NOT NULL`. SQLite uses canonical lower-case UUID text with its existing UUID mapping. No triggers or references that can cascade into bookings. |
| `WeeklyWindow` | `DayOfWeek string`, `StartTime string`, `EndTime string`. Window IDs are internal UUIDs used only for stored replacements. |
| `WeeklySchedule` | `Revision string` and `Windows []WeeklyWindow`. Legacy or initial revision is `0`; subsequent values are canonical lower-case UUID v4 strings. |
| Existing rows | Reuse `availabilities` with professional owner ID and existing UTC minute columns. Existing appointments and `appointment_claims` remain intact. |

Canonical order is Monday through Sunday, then ascending start time. Use exact `HH:MM` with `24:00` only as an end. End must follow start on the same weekday. Distinct overlapping windows and duplicates are invalid. Adjacent windows are legal and remain separate because booking requires one window to contain the whole appointment. An empty replacement closes the week to new bookings. This version caps the schedule at 28 windows. The rollout preflight must identify legacy schedules that cannot be represented, including excess rows, overlaps, malformed times, and noncanonical SQLite identifiers. Hold rollout for operator-assisted repair under the write pause. Upgrade itself changes no legacy values.

### API contracts

| Method | Route | operationId | Request and response | Errors |
| --- | --- | --- | --- | --- |
| GET | `/professionals/me/availability` | `getOwnWeeklyAvailability` | Returns `200 WeeklyAvailability` with `revision` and `windows`. | 401, 403, 500, 503. |
| PUT | Same | `replaceOwnWeeklyAvailability` | Full `WeeklyAvailability` body using the revision last read. Returns 200 and a new revision. | 400, 401, 403, 409, 500, 503. |

Both successes are no-store. When disabled, the route is absent and both methods return router 404. The [approved OpenAPI](../../../api-spec.yaml) describes the enabled routes. Reuse existing typed errors and define a separate 409 schema for `schedule_revision_conflict`, preserving the existing shared error enum.

### Data flow

```mermaid
flowchart LR
  Provider --> ProviderHandler[Professional availability handler]
  Customer --> BookingHandler[Customer booking handler]
  ProviderHandler --> Store[Guarded schedule store]
  BookingHandler --> Booking[Booking service]
  Booking --> Store
  Store --> SQL[(SQLite or PostgreSQL)]
  Advisory[Customer availability GET] -->|Advisory reads| SQL
```

```mermaid
sequenceDiagram
  participant E as Professional edit
  participant D as Database
  participant B as Customer booking
  E->>D: Begin and upsert professional guard
  B->>D: Begin and request same guard
  E->>D: Check revision, replace hours, publish revision
  E->>D: Commit and release guard
  D-->>B: Guard acquired
  B->>D: Read fresh offering, profile, hours and occupancy
  B->>D: Roll back if start is outside the edited hours
```

### Error handling strategy

| Scenario | Behavior |
| --- | --- |
| Previously shown slot removed | POST gets existing 409 `slot_unavailable` if valid otherwise. Customer GET can show an older view and is never a reservation. |
| Two edits with the same revision | First committed edit returns 200. The second returns typed 409 after guard acquisition and writes nothing. If blocked past the budget it instead returns 503. |
| Stored weekly schedule incompatible with new constraints | Provider GET reports sanitized 500. The rollout preflight should catch this condition before activation. Use the paused maintenance and repair procedure for existing invalid data. |
| Held SQLite write lock or PostgreSQL lock/deadline | Use the existing authenticated two-second budget and SQLite's 250 ms busy timeout. The guard adapter tags PostgreSQL SQLSTATE `55P03` (lock unavailable), `40P01` (deadlock), `40001` (serialization failure), and `57014` (query canceled) with `appointment.ErrScheduleTemporarilyUnavailable`, except when the parent request context is canceled. Also tag a transaction failure when its context ended with `DeadlineExceeded`. Extend shared storage error mapping to translate that sentinel to the existing typed 503 with a request ID. A client disconnect or explicit parent cancellation aborts transaction work and does not attempt a new error response. Preserve existing SQLite busy/locked and other storage mappings. |
| Post-delete, insert, revision write or commit failure | Return a sanitized storage error. A pre-commit failure rolls back the replacement. If commit acknowledgement is lost, GET the authoritative week before deciding whether to submit a new edit. No server replay. |

### Observability

Reuse the existing structured operation ID and request ID on storage errors. To honor production errors-only logging, record the desired flag state in deployment configuration. Verify the effective state on each instance before resuming traffic or completing a flag change. With edits disabled, an authenticated synthetic professional must receive 404 for both methods. With edits enabled, confirm a no-store 200 from GET using an isolated synthetic schedule. Measure guard-wait duration, lock failures and stale revisions with low-cardinality engine, operation and outcome labels where the project has telemetry. With no metrics pipeline in merged main, release evidence is the gate output plus existing structured errors. Keep transactions short, with validation and UUID generation outside the lock. PostgreSQL serializes writers for one professional. SQLite serializes writes across its database file. Provider reads are bounded to 29 rows to detect the cap breach. Benchmark representative data before considering indexes or raising the cap. No cache.

### ADRs

| Decision | Chosen | Rejected alternative and consequence |
| --- | --- | --- |
| Guard mechanism | Persistent owner-key upsert inside the same transaction | In-process mutex cannot synchronize independent pools or deployments. SQLite's pinned GORM driver drops `FOR UPDATE`, so it cannot be the common guard. |
| Existing bookings | Honor every committed appointment, including legacy rows without claims | Automatically moving or cancelling appointments would violate booking guarantees. |
| Edit intent | Full replacement with an opaque compare-and-swap revision | Last writer wins can erase edits made in another session. |
| Time and storage | Existing UTC rows with minute precision | Local time introduces DST ambiguity. New storage would add an unnecessary data migration. |

[PostgreSQL 16 transaction isolation](https://www.postgresql.org/docs/16/transaction-iso.html) · [SQLite transactions](https://sqlite.org/lang_transaction.html) · [GORM transaction handles](https://gorm.io/docs/transactions.html)

## Existing behaviour

| Behavior | Where | Disposition |
| --- | --- | --- |
| Booking response, horizon, grid, historical overlap | internal/core/services/scheduling.go:32–43,112–133 and api-spec.yaml | Preserve public behavior. Move decision and writes into the guarded transaction. |
| Advisory customer availability | internal/core/services/scheduling.go:136–154 | Preserve. |
| Unique appointment claims | internal/core/domain/appointment/appointment.go:24–30 | Preserve. |
| Provider service management | cmd/api/main.go:155–160 | Preserve. |
| Direct operator hours SQL | documentation/api.md:97–135 | Restrict to the legacy phase. After cutover, use the same guarded API for corrections. |

## Deployment and rollback

1. Back up the database, verify canonical SQLite UUID values for professionals and references, and audit legacy weekly windows against the new shape and cap. Verify migration on an isolated copy of the existing schema with representative appointments and claims. Use one controlled migration/startup on each deployment with edits disabled.
2. Pause booking and operator schedule writes at ingress. Drain existing in-flight transactions before replacing the booking writer. Deploy guard-aware booking everywhere with edits still disabled. Retire old binaries and direct SQL writers, including operator credentials or processes that can bypass the application. SQLite file write access belongs to the application, backup and the planned maintenance process. PostgreSQL operator roles must lose direct schedule write access. This is an operational requirement, since old SQL cannot be detected reliably by the route flag.
3. With the pause held, verify the schema, fleet version and synthetic booking and failure checks against a disposable database or isolated synthetic fixture. Resume booking on the guard-aware fleet. Enable live routes only after the full two-engine proof, including both race orderings and lock failures, is green. No mixed rollouts with an old writer and enabled edits.
4. Roll back by disabling edits on all instances and draining edit requests. Keep the guard-aware booking writer and table. If recovery requires an old writer, pause booking and all schedule mutations before the old writer returns, and keep edits disabled while it serves. Hours already committed remain authoritative and existing appointments remain valid.

## Test Case table

| Test Name | Input / Precondition | Expected Observable Result | AC | Why It Matters | Falsified By |
| --- | --- | --- | --- | --- | --- |
| TestScheduleGuard_UpgradesAndSerializes | Old schema with hours, legacy appointment and claimed appointment, two pools on each engine | Repeated migration preserves rows. Both first-use and existing-row guard paths serialize. PostgreSQL different keys proceed independently. SQLite returns bounded busy while another writer is held. | AC2, AC4, SEC-3 | Proves additive upgrade and actual engine behavior. | Remove guard update to DO NOTHING, or omit the migration and see guard operations fail. |
| TestRouter_PreventsOverlappingBookings | Existing two-pool overlapping and adjacent bookings on both engines | Exactly one 201 and one 409, full winning claims and valid adjacent booking. | AC2, AC3 | Protects overlap during transaction refactor. | Bypass occupancy and the claim short-count abort together. Verify the claim defense independently in the partial-claims test. |
| TestRouter_RejectsLegacyAppointmentOverlap | Existing off-grid appointment with zero claims | Candidate still rejected, existing row persists unchanged. | AC3 | Protects bookings the unique index cannot see. | Clear loaded occupancy. |
| TestAppointmentRepository_RollsBackPartialClaims | Real overlap and injected claim failure after insert using guard-aware path | Existing appointment and claims intact, failed appointment absent. | AC3, SEC-3 | Preserves database arbiter and rollback proof. | Accept a short claim batch. |
| TestRouter_HandlesBookingStorageErrors | Existing injected storage faults using the write transaction port | Stable sanitized typed 500 and 503, correlated logs, no partial write. | SEC-3 | Keeps existing failure classification. | Map transient error to 500. |
| TestWeeklyAvailability_ConditionalReplacement | Both engines, legacy week, concurrent edits from same revision and coherent provider GET | One replacement commits, other gets stale conflict, snapshots pair the right revision and hours, adjacent windows preserved and empty clearing leaves existing bookings and claims intact. | AC1, AC3 | Prevents lost updates and torn reads. | Skip the revision comparison or move revision read outside the snapshot. For the interleaved read fixture, use SQLite WAL and PostgreSQL repeatable read so the edit can commit between reads. |
| TestWeeklyAvailability_RollsBackAndTimesOut | Both engines, fail after delete and after insert, hold guard under deadline | Prior hours and revision survive. At the store boundary the held guard returns typed SQLite BUSY/LOCKED or the PostgreSQL temporary-error sentinel. The HTTP lock-budget case verifies both map to 503. A subsequent explicit edit works. One attempt per failure. | SEC-3 | Prevents half-written schedules and replay. | Swallow the injected failure or move deletion outside the transaction. |
| TestRouter_ProtectsWeeklyAvailability | Disabled modes and malformed startup config, authenticated eligible/denied fixtures, extra owner fields and invalid nested/oversize requests | Disabled routes give 404, invalid config fails startup, denied requests yield typed 401/403, invalid requests 400, state unchanged. | AC4, SEC-1, SEC-2 | Protects gated rollout and strict ownership. | Allow owner keys or register routes with the flag off. |
| TestRouter_ReplacesWeeklyAvailability | Two eligible owners with distinct windows and revisions. GET and valid/invalid replacements through Gin including adjacent windows, bad midnight and 29 rows | Owner A sees only A’s windows. A’s PUT leaves B’s exact rows and revision intact. 200 no-store returns canonical windows with new revision, stale requests get typed 409 and invalid boundaries get 400. | AC1, SEC-1, SEC-2 | Verifies tenant isolation and actual HTTP behavior. | Drop the owner filter on GET or delete, or allow overlapping windows. |
| TestRouter_LiveAvailabilityBookingOrderings | Both engines, two pools, explicitly sequenced booking-first and edit-first, plus old customer GET | Booking-first 201 followed by edit 200 keeps exact appointment and claims. Edit-first 200 followed by stale-slot booking 409 writes no appointment or claims. Re-opened hours still honor grandfathered bookings. | AC2, AC3 | Proves revalidation after winning the guard. | Move booking schedule reads before the guard. |
| TestRouter_LiveAvailabilityLockBudget | Both engines, hold edit or booking guard until loser returns, then release | Typed sanitized 503 on loser, one attempt, no partial or foreign changes, explicit reread/retry succeeds. | SEC-3 | Proves finite failure without accidental replay. | Ignore the deadline or retry on lock failure. |

Existing test names above remain wired to earlier release sensors. Their intended assertions carry forward. The guard acquisition barriers belong before the first statement or immediately after acquisition for the winner. For successful race orderings, signal loser arrival before the guard and release the winner promptly within SQLite's 250 ms budget. Tests for lock failure deliberately hold the winner until the loser returns. Use independent pools, fixed UTC time and channel barriers, with timeouts as liveness bounds.

## Tasks

| ID | Task | Files | Test rows | Language | Tier | Depends on |
| --- | --- | --- | --- | --- | --- | --- |
| T1 | Add guard schema and transaction primitive, about 150 lines | cmd/api/main.go, internal/adapters/repositories/db_interface.go, internal/adapters/repositories/schedule_guard.go, internal/infra/database/gorm_client.go, internal/core/domain/appointment/repository.go, cmd/api/main_integration_test.go | TestScheduleGuard_UpgradesAndSerializes | Go | Backend | none |
| T2 | Move booking reads and claims under guard, about 260 lines | cmd/api/main.go, cmd/api/main_test.go, cmd/api/main_integration_test.go, internal/core/services/booking_service.go, internal/core/services/scheduling.go, internal/core/services/scheduling_test.go, internal/core/domain/appointment/repository.go, internal/adapters/repositories/appointment.go, internal/adapters/repositories/appointment_integration_test.go, internal/adapters/handlers/http_contract.go | TestRouter_PreventsOverlappingBookings, TestRouter_RejectsLegacyAppointmentOverlap, TestAppointmentRepository_RollsBackPartialClaims, TestRouter_HandlesBookingStorageErrors | Go | Backend | T1 |
| T3 | Add conditional weekly store and core rules, about 205 lines | internal/core/domain/appointment/repository.go, internal/core/services/weekly_availability.go, internal/adapters/repositories/weekly_availability.go, internal/adapters/repositories/weekly_availability_integration_test.go, internal/adapters/repositories/schedule_guard.go | TestWeeklyAvailability_ConditionalReplacement, TestWeeklyAvailability_RollsBackAndTimesOut | Go | Backend | T2 |
| T4 | Wire default-off routes, strict DTOs and contract probes, about 380 lines | api-spec.yaml, cmd/api/main.go, cmd/api/main_test.go, internal/adapters/handlers/http_contract.go, internal/adapters/handlers/provider_handler/weekly_availability.go, .github/ci/openapi.py, .github/ci/schemathesis.toml | TestRouter_ProtectsWeeklyAvailability, TestRouter_ReplacesWeeklyAvailability | Go, Python | Backend | T3 |
| T5 | Verify mixed writers and connect release gates, about 190 lines | cmd/api/main_integration_test.go, .github/workflows/release-checks.yml, documentation/api.md, docs/plans/live-availability-edits/evidence.md | TestRouter_LiveAvailabilityBookingOrderings, TestRouter_LiveAvailabilityLockBudget | Go, Python | Backend | T4 |

T5 extends the existing counted integration step to require five passes per engine for both new router race tests and preserves the current overlap counts. In the public DevKit step, keep the first-booking and provider service management sensor commands and add `spec-coverage.sh docs/plans/live-availability-edits/plan.md` with the existing tracked test-file array and `falsification.sh docs/plans/live-availability-edits/evidence.md docs/plans/live-availability-edits/plan.md`. The evidence file records the new and carried-forward regression mutations against the final tree.

### New files

| New path | Closest existing file | Reason |
| --- | --- | --- |
| internal/adapters/repositories/schedule_guard.go | internal/adapters/repositories/appointment.go, cmd/api/main_integration_test.go | One guard and migration have multiple writers and need an independent upgrade regression. |
| internal/core/services/weekly_availability.go, internal/adapters/repositories/weekly_availability.go, internal/adapters/repositories/weekly_availability_integration_test.go | internal/core/services/scheduling.go, internal/adapters/repositories/appointment.go | Conditional stored-week management has its own boundary and repository proofs. |
| internal/adapters/handlers/provider_handler/weekly_availability.go | internal/adapters/handlers/provider_handler/provider_handler.go | Availability has its own gated HTTP contract. |
| docs/plans/live-availability-edits/evidence.md | docs/plans/provider-service-management/evidence.md | The new gate needs proof for the availability plan and its distinct concurrency failures. |

## Open questions

The approved plan uses full-week replacement, a 28-window cap, and a default-off release. The production rollout owner must verify existing database contents and fleet writer inventory before enablement.

## Review log

- December 16, 2026 · Round 1, 7.4/10. Addressed intermediate contract wiring, test file pairing, booking clock timing, transient errors, cross-owner proof, and release sensor paths.
- December 16, 2026 · Round 2, 9.0/10. Plan review passed. Clarified raw SQLite and classified PostgreSQL failures in the store-level test.

- December 16, 2026 · User approved the plan and OpenAPI for implementation. Keep all 17 exclusions local and all changes uncommitted.

### Review regression checks

- AC1 and SEC-2. Verify generated Swagger body and response references and the approved nested constraints. Parity must fail if an annotation field or projected constraint drifts.
- AC4. Boot the compiled API with the flag unset and false. Authenticated GET and PUT must return 404 in both modes. Always-on service construction must fail this probe.
- SEC-1. In `TestWeeklyAvailability_ConditionalReplacement`, use an unrelated account with a current revision for the target profile. Both engines must reject the mismatch and preserve both schedules. Removing the transaction owner recheck must fail the test.
- SEC-2. Run `FuzzWeeklyAvailabilityWindowJSON` on valid, missing, duplicate, unknown, null, and arbitrary nested input. Valid seeds must decode to their exact fields. Replacing strict nested validation with standard binding must fail the malformed seeds.
