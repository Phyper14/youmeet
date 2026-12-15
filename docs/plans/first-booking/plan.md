# Plan — Book a first appointment with an independent professional

Status: approved · Branch: feat/first-booking · Language: Go (module minimum 1.21), Gin 1.9.1, GORM 1.30.3 · Tier: Backend · Depth: Full (authentication and concurrent writes)
Gates: `test -z "$(gofmt -l cmd internal)" && go vet ./... && golangci-lint run && go test -race ./... && go test -race -tags=integration -coverpkg=./... -covermode=atomic -coverprofile=/tmp/youmeet-first-booking.cover ./... && go tool cover -func=/tmp/youmeet-first-booking.cover | awk '/^total:/ { sub(/%/, "", $3); found=1; passed=($3 >= 85) } END { exit !(found && passed) }' && govulncheck ./... && bash ~/.agents/harness-devkit/git-hooks/dup-gate.sh --worktree`

## Goal

A signed-in customer with a published service link can list available times on a UTC date, book one, and see the resulting appointment in their own existing list. Concurrent requests across services, customers, and API instances can never create overlapping appointments for the same professional. The guard runs in PostgreSQL and SQLite.

## Requirements & ACs

- **AC1** — Valid credentials for any existing role return HTTP 200 with a usable bearer token and the existing user shape. A new email can register as any of the three existing roles and receives 201. An existing email receives 400, including when two registration requests race. Provider account and role profile creation commit together. New registrations use bcrypt cost 12 and existing hashes remain valid.
- **AC2** — An authenticated customer requesting an independent professional's configured service receives sorted, unique, future starts for the requested date, with candidates removed if they overlap an existing scheduled appointment. A valid offering with no starts returns an empty array. Missing, mismatched, unconfigured, or company-affiliated offerings return 404.
- **AC3** — A customer booking an eligible start receives 201 with a persisted scheduled appointment for that customer and professional. End time equals start plus service duration. That appointment appears in their existing list. A future start within the date horizon that falls outside working hours, an elapsed start within the horizon, or a start conflicting with any scheduled appointment returns 409.
- **AC4** — For two simultaneous valid bookings with overlapping intervals for one professional, an available database yields one 201 and one 409. Only the winner's appointment persists. During a storage outage or timeout, a request may receive 503, and the overlap invariant still holds. An immediate identical retry returns 409. Non-overlapping bookings and bookings for different professionals can succeed. The same assertions run against both databases using independent connection pools.
- **SEC-1** — Protected operations require a valid unexpired bearer token for a `client`. Absent, malformed, unknown, replaced, or expired credentials return 401. Other roles and list access for another customer return 403. Booking rejects any supplied `client_id` and takes identity from the token.
- **SEC-2** — Tokens are cryptographically random, stored as digests, expire after one hour, and are replaced by the next successful login. A token remains usable across service restarts until replaced or expired. Successful login and successful customer reads send `Cache-Control: no-store`. Runtime secrets and customer data stay out of logs.
- **SEC-3** — Registration, login, availability, and appointment routes bound and validate inputs before domain lookups. Bad input returns 400. Registration retains the existing 400 response shape and returns a generic validation or duplicate message. The other error responses are typed and include request IDs. A temporary database failure returns 503. Other unexpected failures return 500. No internal error, SQL, or credentials are exposed. A failed booking leaves neither a partial appointment nor partial time claims.

## Out of scope

Browser UI, catalog discovery, provider self-service and company staff management, date exceptions, buffers, rescheduling, cancellation, reminders, payments, session refresh and logout. The initial customer link contains the professional and service IDs. An operator provisions these records and weekly hours as documented, before they are handed to customers.

## Codebase context

Map: `docs/plans/first-booking/codebase-map.md`, reused from the project objective map at ancestor `9afe6ea`.

Baseline blast radius: 10 traced symbols · 8 direct call sites · 0 Go test files · 4 product HTTP routes · 6 migrated models. The following additional boundaries belong to this milestone.

| Changed symbol or surface | Callers | Second-order risk | Verdict |
|---|---|---|---|
| `NewAuthService`, `Login`, `ValidateToken` (`internal/core/services/auth_service.go:21`, `:88`, `:109`) | Composition at `cmd/api/main.go:45`, login at `internal/adapters/handlers/auth_handler/auth_handler.go:64`. Validator is declared at `internal/core/domain/auth/repository.go:12` and has no current runtime caller. | Old UUIDs cannot be validated. Existing API consumers sign in again. | Extend and wire. |
| `BookAppointment` handler, service, and write port | `cmd/api/main.go:62` → `internal/adapters/handlers/appointment_handler/appointment_handler.go:28` → `internal/core/services/booking_service.go:38`. The port is at `internal/core/domain/appointment/repository.go:9` and its only implementation is at `internal/adapters/repositories/appointment.go:17`. | Current body contains client ID and success is 200. Existing docs describe that contract at `documentation/api.md:74`. | Replace the old write end to end, retaining its route. |
| `GetAppointments` handler | `cmd/api/main.go:63` → `internal/adapters/handlers/appointment_handler/appointment_handler.go:45` → `internal/core/services/booking_service.go:47` → `internal/adapters/repositories/appointment.go:27`. | Existing consumers must authenticate. Keep the existing path, fields, and unspecified ordering. | Require a matching customer. |
| `NewBookingService`, service and availability reads | The constructor currently has one caller at `cmd/api/main.go:46`. `GetServiceByID` and `AvailabilityRepository.GetByProfessional` have no runtime callers (`internal/adapters/repositories/service.go:21`, `internal/adapters/repositories/appointment.go:51`). | The legacy UUID array remains advisory data, and the new booking projection uses indexed scalar columns. | Extend composition and existing read adapters. |
| `DBClient` (`internal/adapters/repositories/db_interface.go:4`) | Implementations at `internal/infra/database/sqlite_client.go:9` and `internal/infra/database/postgres_client.go:9`, factory at `internal/infra/database/factory.go:8`. Consumer adapters compose at `cmd/api/main.go:38`. | Preserve existing CRUD behavior and driver choice while adding context, transactions, and conflict-aware writes. | Extend both adapters through one shared implementation. |
| `GetByEmail`, `GetByID`, and `GetProfessionalByID` (`internal/adapters/repositories/user.go:21`, `:27`, `:69`) | Registration at `internal/core/services/auth_service.go:32`, login at `:90`. The ID lookups have no current runtime callers. | Both lookups currently return a non-nil zero user alongside an error. Registration discards that error and sees a duplicate on a missing email. Distinguish missing users from actual storage failures and return nil for misses. | Extend. |
| Service ownership, session and booking claims schema | Startup migrates six domain models at `cmd/api/main.go:25`. Existing wire consumers use `README.md:83` and `documentation/api.md:47`, `:74`, `:105`. Update the stale appointment routes, request body and response status examples. | Add one nullable service field and two tables without rewriting old rows. Retire all old API writers before deploying the new booking path. | Additive migration, coordinated deployment. |

## Reuse Map

| Planned component | Decision | Evidence |
|---|---|---|
| API router and auth/appointment handlers | extend | `cmd/api/main.go:48`, `internal/adapters/handlers/auth_handler/auth_handler.go:52`, and `internal/adapters/handlers/appointment_handler/appointment_handler.go:21` already provide composition, auth, and appointments. Extract route construction for in-process HTTP tests and configure explicit server timeouts in the composition root. |
| AuthService and user reads | extend | `internal/core/services/auth_service.go:88` keeps bcrypt and makes issuance/validation durable. `internal/adapters/repositories/user.go:21` already reads a user by ID and the existing account/profile repositories provide the registration writes. |
| Session persistence | new | `internal/adapters/repositories/user.go:17` handles user records. A session has its own lifetime and secret digest, so it uses a separate store and model. |
| BookingService and schedule policy | extend | `internal/core/services/booking_service.go:11` already owns booking. Share one pure scheduling policy with availability instead of adding a parallel use case service. |
| Service, professional, and weekly-hours reads | extend | `internal/adapters/repositories/service.go:21`, `internal/adapters/repositories/user.go:69`, and `internal/adapters/repositories/appointment.go:51` already define the paths to those records. |
| Appointment repository and claims | extend | `internal/adapters/repositories/appointment.go:17` is the only booking writer. Extend it to persist the appointment and its claims atomically and read scheduled intervals. |
| Shared GORM adapter and migration | extend | CRUD methods in `internal/infra/database/sqlite_client.go:22` and `internal/infra/database/postgres_client.go:22` are duplicated. Keep both factories and consolidate their common methods when adding transaction support. |
| API documentation and operator setup | extend | `documentation/api.md:74` and `:135` already describe HTTP calls and examples. Add provisioning and a runnable flow there. |

## Design

### Context

Gin handles HTTP and credential extraction. Core services own authorization-dependent booking and schedule rules. Repository adapters own persistence and conflict enforcement. This repository has no frontend or BFF for this milestone.

### Technology decisions

| Decision | Choice | Version | Rationale | Alternatives rejected |
|---|---|---|---|---|
| Runtime and transport | Go standard library and existing Gin | Go 1.21 source floor, Gin 1.9.1 | Existing module and routing conventions. | Framework replacement would expand the migration. |
| Persistence | Existing GORM adapters | GORM 1.30.3, PostgreSQL and SQLite drivers 1.6.0 | Keep both configured databases and prove the same booking invariant on both. Run PostgreSQL integration on 16 and SQLite on the pinned driver's bundled engine. | PostgreSQL-only locking would exclude the local SQLite setup. |
| Credentials | bcrypt password verification and opaque bearer sessions | Existing x/crypto 0.31.0, standard-library crypto/rand and SHA-256 | Verify existing hashes at their stored cost, use cost 12 for new registrations, and replace sessions on the next sign-in. | Stateless tokens add key management and complicate revocation. |

Vendor references used in place of the unavailable Context7 connector are [GORM transactions](https://gorm.io/docs/transactions.html), [GORM upsert](https://gorm.io/docs/create.html#upsert-on-conflict), [Gin middleware](https://gin-gonic.com/en/docs/middleware/), [Go crypto/rand](https://pkg.go.dev/crypto/rand), [PostgreSQL unique indexes](https://www.postgresql.org/docs/16/indexes-unique.html), and [SQLite constraints](https://www.sqlite.org/lang_createtable.html).

### Security architecture

Untrusted JSON, path/query values, and bearer headers enter at Gin. The application expects TLS termination before network exposure. Customer identity is loaded from the persisted token digest and the current user role. Operational database credentials come from runtime configuration. Public ingress configuration sits outside this implementation. Session token plaintext crosses only the successful login response and the client's Authorization header.

| OWASP risk | Mitigation and evidence |
|---|---|
| A01 Broken Access Control | Customer role and list ownership, identity from session. SEC-1. |
| A02 Security Misconfiguration | No-store for successful token and private read responses. Bound HTTP request handling and disable trusted proxy inference. SEC-2 and SEC-3. |
| A03 Software Supply Chain Failures | No new runtime dependencies. Run the configured vuln gate. |
| A04 Cryptographic Failures | Use bcrypt at cost 12 for new passwords, preserve verification of old hashes, and store a SHA-256 digest of the 32-byte random session token. SEC-2. |
| A05 Injection | Strict, bounded transport inputs and bound query values. SEC-3. |
| A06 Insecure Design | Shared database uniqueness and atomic writes. AC4. |
| A07 Authentication Failures | Enforce expiry, replacement, and invalid credentials. SEC-1 and SEC-2. |
| A08 Software or Data Integrity Failures | Atomic claim and appointment writes. AC4 and SEC-3. |
| A09 Security Logging and Alerting Failures | Correlate request ID and operation, redact auth and customer data. SEC-3. |
| A10 Mishandling of Exceptional Conditions | Classify errors, bound the operation, and roll back failed writes. SEC-3. |

### Components

| Component | Interface and responsibility | Test seam |
|---|---|---|
| Gin routes | `newRouter(*services.AuthService, *services.BookingService) *gin.Engine`. Existing auth handler owns credential endpoints and customer middleware. Use `gin.New` with safe recovery and `SetTrustedProxies(nil)`. The appointment handler performs strict decoding, calls core, maps errors, and writes typed DTOs. | Real router with `httptest.NewRecorder` and persisted fixtures. |
| AuthService and session persistence | Keep `Login(context.Context, *auth.AuthRequest) (*auth.AuthResponse, error)` and `ValidateToken(context.Context, string) (*user.User, error)`. Add an `auth.AccountRepository` for `GetByEmail`, `GetByID`, and `CreateAccount(context.Context, auth.NewAccount) error`, implemented by the existing user adapter. Add `auth.SessionRepository` with `Replace(context.Context, auth.Session) error` and `GetByDigest(context.Context, string) (auth.Session, error)`. Use an injected clock. | In-process HTTP and digest/expiry checks on stored rows. |
| BookingService and schedule | `ListAvailableSlots(context.Context, uuid.UUID, uuid.UUID, time.Time) (appointment.AvailableSlots, error)` and `BookAppointment(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, time.Time) (*appointment.Appointment, error)`. Booking parameters after context are customer, professional, service, and start. Core owns the weekly schedule and shared interval rules. | Fixed UTC clock and pure grid inputs. |
| Existing read adapters | Read the projection `GetBookableService(context.Context, uuid.UUID) (service.BookableService, error)`, use the existing professional lookup by ID and weekly hours lookup, and add `ListScheduled(context.Context, uuid.UUID, time.Time, time.Time) ([]*appointment.Appointment, error)`. Use the supplied context and select the fixed timestamp predicate using `DBClient.DialectName() string`. | SQLite and PostgreSQL fixture rows. |
| Appointment writer | Replace the direct write with `CreateAppointmentWithClaims(context.Context, *appointment.Appointment, []int64) error`. Given ascending distinct UTC bucket keys, persist all claims and their appointment or roll back. | Competing writes from independent pools and direct persisted row counts. |
| Shared GORM adapter | `WithContext(context.Context) DBClient`, `Transaction(context.Context, func(DBClient) error) error`, and `InsertOnConflict(value any, keyColumns, updateColumns []string) (int64, error)`. Empty update columns mean do nothing, and nonempty columns are an explicit update allowlist. `DialectName() string` exposes the fixed dialect used for the interval predicate. `WithContext` and transaction wrapping return a new context-bound client. Existing CRUD stays callable. | Bound parameters with both engines, affected-row counts, rollback after explicit error. |

### Data structures

| Structure | Typed fields and semantics |
|---|---|
| `services.independent_professional_id` | nullable UUID. Operator assignment is authoritative for this milestone. NULL means unavailable. Existing `professional_ids` is left intact. `service.BookableService` is a projection of ID, nullable independent professional ID, and integer duration. Any duration outside 15–480 minutes or off the 15-minute grid makes the offering unavailable. |
| `auth.NewAccount` | User `user.User`, Company `*user.Company`, Professional `*user.Professional`. Core supplies only the profile whose role requires one. The adapter persists using the existing account/profile repositories within one transaction. |
| `auth.Session` and `sessions` | UserID UUID primary key, TokenDigest string (64 lowercase hex chars) unique and non-null, ExpiresAt time.Time non-null. Generate 32 random bytes with `crypto/rand`, encode as raw base64url, hash the raw bytes. Update by user ID in one upsert. Compare expiry to current UTC in Go. |
| `appointment.AvailableSlots` | ProfessionalID and ServiceID UUID, Date time.Time at UTC midnight, DurationMinutes int, StartTimes []time.Time. A start is on a UTC 15-minute boundary. A window ending at `24:00` permits appointments ending exactly at next midnight. Accept dates today through day 13 inclusive, using the server clock. Starts must be strictly after now and the entire interval must fit within a configured weekly window on that UTC date. |
| `availabilities` rows | Reuse the existing GORM-named table. Weekday is one of the lowercase English weekday names. Times are same-day 24-hour `HH:MM`, with `24:00` allowed as an end only. Multiple windows are evaluated individually. Duplicate candidates are deduplicated. Inverted or unparseable windows return 500 for that offering. |
| `appointment_claims` | ProfessionalID UUID and BucketStartUnix int64 form a non-null composite primary key, with GORM auto-increment off. AppointmentID UUID is non-null. The bucket is the UTC Unix second at each 15-minute start in the half-open interval. The adapter creates the appointment first and claims second in the same transaction. Up to 32 claims per appointment. |

Availability excludes intersections using `existing.StartTime < candidate.EndTime && existing.EndTime > candidate.StartTime`. Read scheduled rows for that professional intersecting the day. Use timestamp comparisons on PostgreSQL and conservative inclusive `julianday` bounds widened by one second on SQLite, with exact overlap determined using decoded Go times in both cases. Booking checks existing intervals before the write transaction to account for pre-milestone records, including valid off-grid ones. Rows with a zero professional or non-positive interval do not occupy time. Keep them visible in the owner's existing list. The database uniqueness check is authoritative for competing new writes.

Suspend old writers before rollout. Provisioning changes to ownership, duration, and schedule are applied while booking traffic is stopped. Existing appointments, including any valid historical intervals, are retained. Add the new nullable column, tables, and an index on appointment professional ID plus status through existing startup migration. The schema may remain after application rollback, but restarting the unprotected old writer would break the invariant. To roll back, stop writes and retain the protected release until a safe replacement is ready.

### API contracts

| Method | Route | operationId | Request | Response | Errors |
|---|---|---|---|---|---|
| POST | `/auth/register` | registerUser | RegisterRequest | 201 RegisterResponse | 400 existing shape, 500, 503 |
| POST | `/auth/login` | createSession | LoginRequest | 200 LoginResponse | 400, 401, 500, 503 |
| GET | `/professionals/{professionalId}/services/{serviceId}/availability?date=YYYY-MM-DD` | listAvailableSlots | Path and UTC date | 200 Availability | 400, 401, 403, 404, 500, 503 |
| POST | `/appointments` | bookAppointment | BookAppointmentRequest | 201 Appointment | 400, 401, 403, 404, 409, 500, 503 |
| GET | `/appointments/{clientId}` | listCustomerAppointments | Client ID path | 200 AppointmentList | 400, 401, 403, 500, 503 |
| GET | `/health-check/liveness`, `/health-check/readiness` | getLiveness, getReadiness | None | 200 current probe shapes | None added |

The full OpenAPI 3.1 contract is `api-spec.yaml`. Login and registration are public. Registration keeps its existing email and role validation, success payload, and 400 response shape. Login uses the same email syntax as registration, including valid internationalized addresses. Apply a 4 KiB JSON body limit to registration, login, and booking. The availability and appointment routes require a customer bearer session. Probes remain public.

### Data flow

```mermaid
flowchart LR
    C[Customer] --> H[Gin auth and appointment handlers]
    H --> A[AuthService]
    H --> B[BookingService]
    A --> R[Existing repository adapters and session store]
    B --> R
    R --> DB[(PostgreSQL or SQLite)]
```

```mermaid
sequenceDiagram
    participant C as Customer
    participant H as Gin handlers
    participant A as AuthService
    participant B as BookingService
    participant D as Repository adapters and database
    C->>H: POST /auth/login
    H->>A: Check credentials
    A->>D: Replace session by user ID
    H-->>C: 200 with bearer token
    C->>H: GET availability for date
    H->>A: Validate customer session
    A->>D: Load session and user
    H->>B: List available starts
    B->>D: Read offering, windows, scheduled intervals
    H-->>C: 200 with available starts
    C->>H: POST /appointments with bearer token
    H->>A: Validate customer session
    H->>B: Book as authenticated customer
    B->>D: Check offering, schedule, and existing appointments
    B->>D: Insert appointment and all claims in one transaction
    alt Claims committed
        H-->>C: 201 with appointment
    else Overlapping claim
        H-->>C: 409 slot_unavailable
    end
```

### Edge cases & error handling

| Scenario | Expected result | Logs and retries |
|---|---|---|
| Bad JSON, unexpected keys (including `client_id`), duplicate keys, trailing JSON, invalid IDs, malformed or off-grid time, repeated date, or date outside horizon | 400 `invalid_request`. Limit JSON bodies to 4 KiB and password input to 72 UTF-8 bytes. Use the existing email validator for both registration and login, with no additional email-only length or character limit. Registration maps validation errors to the legacy shape with a generic message. Accept standard hyphenated non-zero UUIDs in either hex case, reject other forms. Accept only `YYYY-MM-DDTHH:MM:00Z` on the defined grid. | No automatic retry. |
| Missing or unrecognized token, expired or replaced token, or bad credentials | 401 `unauthorized`. Protected routes send `WWW-Authenticate: Bearer`. Reject duplicate Authorization headers and accept HTTP bearer scheme case-insensitively with one space and a canonical 43-character token. | No automatic retry. |
| Non-client session or client path ID mismatch | 403 `forbidden`. | No automatic retry. |
| Bad professional/service pairing or unpublished offering | 404 `offering_not_found` on list and book. | No automatic retry. |
| Past start within the horizon, outside configured hours, or overlapping existing or concurrent booking | 409 `slot_unavailable`. Re-read availability. Intervals sharing only a boundary are valid. | No automatic retry. |
| Invalid configured weekly window or unexpected DB failure | 500 `internal_error`; infrastructure wraps with `%w`, transport maps sentinel errors by `errors.Is`. The adapter maps `gorm.ErrRecordNotFound` to the domain missing-record sentinel. Missing email permits registration and is invalid credentials at login. Account, profile, and session storage failures are classified as 503 or 500. Within registration, use the conflict-aware insert with the email key only. A zero affected row count maps to duplicate 400, even if both requests missed the preceding lookup. A profile insert failure rolls back its user and returns the typed storage error. Missing session or its linked user is unauthorized on protected routes. Other lookup and session write errors remain storage errors. | Log once at HTTP boundary using stable fields. |
| Storage contention or deadline | 503 `unavailable` after at most 2 seconds per request for DB work. Map deadline, SQLite busy/locked, and PostgreSQL connection loss or transient availability errors to 503. No application retry. A lost response or uncertain commit is reconciled via the owner's list. | Log once. Never automatically replay after an uncertain commit. |

The appointment write transaction starts with the appointment insert, so it does not upgrade an existing SQLite read snapshot. Insert the claims as a batch with a targeted conflict clause on `(professional_id, bucket_start_unix)`. A count smaller than the requested number returns the slot-unavailable sentinel and aborts the transaction, including any claims inserted earlier in the batch. Other DB errors keep their own classification. Set SQLite busy timeout to 250 ms on every pooled connection using the pinned driver DSN option `_busy_timeout=250` so contention does not consume the whole request budget. Pass context through every new read and write. Use a bounded `http.Server` with 2-second header, 5-second read, 10-second write, and 30-second idle timeouts. On SIGTERM or interrupt, stop accepting traffic, give in-flight requests up to 30 seconds, then close the DB pool. Startup or listener errors fail the process. The shared root DB adapter exposes `Close() error` for the pool.

### Observability & performance

Emit one structured error record for 5xx with UTC timestamp, server-generated request UUID, operation ID, status, and stable error class. Avoid logging URIs, raw errors, IDs identifying users, tokens, SQL arguments, and request bodies on the changed paths. Return the request UUID in typed errors. Do not use the default Gin logger or interpolated GORM query logging for these paths. Availability enumerates at most 96 starts on a day and uses bulk range reads. Booking performs no external calls and writes at most 32 claims plus the appointment. Availability is uncached. A separate tracing or metrics stack is unnecessary for this milestone.

### Decisions (ADRs)

| Decision | Chosen | Rejected alternative and consequence |
|---|---|---|
| Provisioning and UX | Operator-configured service/professional IDs and weekly UTC hours. Use API as the customer surface. | Provider and customer UIs would add scope before the booking rules are proven. The first workflow requires a service link and does not infer time zones. |
| Cross-database overlap | Composite uniqueness at 15-minute granularity with all claims and appointment in one commit. | A unique start timestamp misses staggered overlap. A process mutex fails across replicas. PostgreSQL exclusion constraints would require separate SQLite enforcement. The slot grid and duration restrictions keep the same guard valid for both. |
| Account session | One persisted, expiring opaque token per account, replaced on login. | A volatile token is unusable after restart. Signed stateless tokens add key management. This choice means a new sign-in replaces the previous session on other devices. |
| Existing clients and legacy data | Keep both appointment paths, authenticate both, derive the booking customer from the token, and retire the old writer at rollout. | Keeping the anonymous writer bypasses both ownership and concurrency checks. Existing clients must update the request payload and handle the new 201 and 409 responses. |

## Existing behaviour

| Current behaviour | Where | Depended on by | Disposition |
|---|---|---|---|
| Registration intends to create users for three roles, but rejects a new email because the repository returns a non-nil zero user on a miss. | `internal/adapters/handlers/auth_handler/auth_handler.go:21`, `internal/core/services/auth_service.go:29`, `internal/adapters/repositories/user.go:27` | Public registration callers and the customer sign-in flow | Change. Correct the missing-email path, retain the 201 and duplicate 400 shapes, enforce atomic provider profile creation, and distinguish storage errors. |
| Health routes return HTTP 200 and fixed status strings. | `cmd/api/main.go:65` | Compose liveness check and deployments | Preserve. |
| Login returns an unpersisted token. | `internal/core/services/auth_service.go:88` | Existing sign-in clients | Change. Keep 200 and the token/user fields. Old token format is invalid. |
| Appointment create accepts a supplied client ID and returns 200. | `internal/adapters/handlers/appointment_handler/appointment_handler.go:21` | Existing booking clients | Change. Token owns identity and success is 201. Remove the old repository writer at endpoint cutover, leaving one booking path. |
| Client list is public and queries by the requested client ID. | `internal/adapters/handlers/appointment_handler/appointment_handler.go:37` | Existing list consumers | Change. Require identity and same customer ID while preserving the path and response fields. |

## Test Case table

| Test Name | Input / Precondition | Expected Observable Result | AC | Why It Matters | Falsified By |
|---|---|---|---|---|---|
| TestGormClient_ConflictAndRollback | SQLite temp file and PostgreSQL private schema, parameterized writes and deliberate transaction error | First insert affects one row, conflicting ignore affects zero, explicit update preserves one row and changes the specified column, forced error rolls back all work | AC4, SEC-3 | Both engines support the required atomic write primitives | Remove the rollback or use an unconditional insert |
| TestRouter_RegistersAllExistingRoles | Register a client, a company, and a professional with distinct unregistered emails, including an internationalized email | Each gets 201 with message and user role, no password field, and a cost-12 hash at rest. Company and independent professional each have their matching persisted profile. The client can sign in with the internationalized address | AC1 | Session work preserves account onboarding | Treat a missing email as duplicate, restore default bcrypt cost, or restrict login to ASCII |
| TestRouter_RejectsDuplicateRegistrationAndSanitizesFailures | Re-register an existing email, start two registrations at the same-email insert barrier, send bad JSON, then inject transient user lookup/create failures and a profile write failure | Duplicate and invalid requests return legacy 400 shape. The race has one 201 and one 400, with a single account. Storage failures return 503 or 500 with a request ID and no raw database data. The failed profile has no associated user or profile row | AC1, SEC-3 | Distinguishes actual duplicates, malformed requests, and database failures | Remove the affected-row check, commit the user without its profile, or pass through the adapter error |
| TestRouter_PreservesHealthResponses | Request both probe routes | Both 200 with existing alive and ready values | AC1 | Deployment probes still operate | Change an expected probe response |
| TestRouter_LoginIssuesDurableSession | Register and log in with a valid password, recreate service with same DB | 200 with token and user, no-store, token decodes to 32 bytes, persisted digest matches and no raw token is stored, recreated AuthService authenticates the token, and a user with a pre-existing cost-10 hash can log in | AC1, SEC-2 | Proves credentials authenticate across service restart | Keep the old UUID-only path or persist raw token |
| TestRouter_RejectsUnusableSessions | Absent, legacy UUID, shape-invalid, unknown, duplicated, replaced, and exactly expired tokens | Owner list returns 401 with bearer challenge and request ID for every case. Replacement token before expiry succeeds | SEC-1, SEC-2 | Prevents reuse of expired or obsolete credentials | Skip expiry or replacement checks |
| TestRouter_ProtectsCustomerList | Valid client token against own and another client's UUID, valid professional token against own ID and anonymous caller | Own list 200 with existing fields or empty array and no-store. Cross-client results contain no records. Different customer or role 403. Anonymous caller 401 | SEC-1, SEC-2 | Prevents identity substitution and verifies the owner's existing path | Remove the role/identity check or the no-store header |
| TestRouter_ValidatesLoginAndRedactsFailures | Correct and wrong credentials, invalid email, 72/73 password bytes, duplicate/unknown fields, trailing JSON, body at 4096/4097 bytes, unavailable session DB and unexpected DB error | Valid shape proceeds, bad shape 400, bad credentials 401, temporary storage 503, unexpected 500. Errors carry a request ID and logs/response contain no credential, SQL, or customer data | AC1, SEC-2, SEC-3 | Proves malformed requests and storage failures are safe | Log input or expose the DB error |
| TestRouter_DistinguishesIdentityFromStorageErrors | Missing email, missing session, missing session user, and injected transient or unexpected failures during email, session, or user lookup | Missing records produce 401. Transient failures produce 503, unexpected failures 500. Protected 401 carries Bearer challenge and login 401 has none | SEC-1, SEC-3 | An outage cannot masquerade as bad credentials | Collapse lookup errors into unauthorized |
| TestHTTPServer_BoundsAndDrainsRequests | Send an incomplete header on loopback. Start a second request that has already reached its handler, then initiate shutdown | Slow header is disconnected under the configured header deadline. Active request finishes during drain before the pool closes, and listener rejects new requests | SEC-3 | Protects server resources and avoids interrupting a healthy commit | Remove header timeout or close pool before shutdown |
| TestBookingService_EnumeratesWorkingStarts | Fixed UTC clock, 30-minute service, adjacent/duplicate windows, morning booking, today and day 13; include a legacy scheduled booking with non-UTC offset | Exact sorted starts with elapsed and intersecting ranges excluded, matching end boundary allowed, no duplicates | AC2 | Locks down interval and UTC semantics shared by both operations | Change half-open overlap to inclusive or ignore duration |
| TestRouter_ListsOnlyBookableOfferings | Seed a bookable independent offering, an offering with no starts, mismatched IDs, an unlinked service, invalid duration, and a company professional | 200 with no-store and sorted starts, empty array for valid empty day, 404 for invalid pairings or ineligible offerings | AC2, SEC-2 | A customer receives times for the selected eligible service | Ignore service ownership or remove the no-store header |
| TestRouter_ValidatesAvailabilityRequests | Canonical and uppercase UUIDs, zero, whitespace, hyphenless and malformed IDs, valid date, repeated date, invalid length/calendar date, yesterday/day 14, anonymous and non-client callers | Valid cases 200, malformed/horizon cases 400, missing auth 401 and wrong role 403 | AC2, SEC-1, SEC-3 | The list route shares full validation and access controls | Accept invalid date or bypass customer middleware |
| TestRouter_BooksAndListsOwnedAppointment | Valid session chooses a slot returned by availability, with fixed service duration | 201 with expected start/end, client, service, professional and scheduled status. Owner GET contains the same ID, and availability no longer shows its overlapping starts | AC2, AC3 | Proves the full customer flow against the API and database | Leave end time unset or return the previous HTTP 200 |
| TestRouter_RejectsLegacyAndInvalidBookingRequests | Old `client_id` payload, anonymous submission, non-client token, invalid/off-grid/elapsed start, wrong professional pairing, start extending beyond window, oversized or duplicate-key JSON | 400 for invalid shape/grid, 401/403 for auth, 404 for missing offering, 409 for elapsed/unavailable slot. No appointments or claims inserted | AC3, SEC-1, SEC-3 | Closes old anonymous or caller-selected identity paths and enforces schedule | Decode client_id or remove schedule containment |
| TestRouter_PreventsOverlappingBookings | Two clients and services through independent pools on each DB. Barrier before first write, one request 09:00–09:30 and other 09:15–09:45 for the same professional. Retest identical retry, slot immediately next to winner, and same slot for another professional | Exactly one concurrent 201 and one 409, one persisted winner with two claims, retry 409, adjacent and different-professional bookings succeed | AC4 | Proves cross-process equivalent and cross-service enforcement for different start times | Skip authoritative claims or add service to the uniqueness key |
| TestRouter_RejectsLegacyAppointmentOverlap | Both databases contain a legacy scheduled 09:07–09:26 appointment for a real professional with no claims. Attempt 09:15–09:45 | Overlapping starts are absent from availability, POST returns 409, and no claims or new appointment exist | AC2, AC3 | Previously stored valid bookings still block time | Skip scheduled interval lookup |
| TestAppointmentRepository_RollsBackPartialClaims | Attempt two claims with only the second already occupied. Also inject a DB failure after appointment insert | Losing appointment and its free bucket are absent in both cases. A later valid booking can occupy the free bucket | AC4, SEC-3 | Prevents stranded claims and partial bookings | Commit a short claim batch or swallow the write error |
| TestRouter_ClassifiesSQLiteWriteContention | Keep a writer transaction open on a separate SQLite pool through the attempted booking. Release it after the response | Booking returns 503 with no persisted records for the request. The retry issued after the lock clears can succeed | SEC-3 | Bounded driver waiting fails safely and exposes a retryable response | Map busy to 500 or insert outside the transaction |
| TestRouter_HandlesBookingStorageErrors | Temporary unavailable, invalid stored hours, and unexpected storage errors including DB details | 503 for temporary failure, 500 for invalid config/unexpected failure. Stable typed error and matching structured request ID, no leaked SQL, no partial records | SEC-3 | A write failure can be diagnosed without exposing internals | Return raw failure details or success after storage error |

## Tasks

| ID | Task | Files | Test rows | Language | Tier | Depends on |
|---|---|---|---|---|---|---|
| T1 | Extend shared database primitives and prove them on both engines (~175 changed lines). | `internal/adapters/repositories/db_interface.go`, `internal/infra/database/gorm_client.go`, `internal/infra/database/gorm_client_integration_test.go`, `internal/infra/database/sqlite_client.go`, `internal/infra/database/postgres_client.go` | TestGormClient_ConflictAndRollback | Go 1.21 / GORM 1.30.3 | Backend | — |
| T2 | Fix and harden account registration and extract the router while preserving probes (~215 lines). Operations `registerUser`, `getLiveness`, `getReadiness`. | `cmd/api/main.go`, `cmd/api/main_test.go`, `internal/core/domain/auth/auth.go`, `internal/core/domain/auth/repository.go`, `internal/core/services/auth_service.go`, `internal/adapters/repositories/user.go`, `internal/adapters/handlers/http_contract.go`, `internal/adapters/handlers/auth_handler/auth_handler.go` | TestRouter_RegistersAllExistingRoles, TestRouter_RejectsDuplicateRegistrationAndSanitizesFailures, TestRouter_PreservesHealthResponses | Go 1.21 / Gin 1.9.1 | Backend | T1 |
| T3 | Make sign-in durable and classify credential versus storage errors (~215 lines). Operation `createSession`. | `cmd/api/main.go`, `cmd/api/main_test.go`, `internal/core/domain/auth/auth.go`, `internal/core/domain/auth/repository.go`, `internal/core/services/auth_service.go`, `internal/adapters/repositories/session.go`, `internal/adapters/handlers/http_contract.go`, `internal/adapters/handlers/auth_handler/auth_handler.go` | TestRouter_LoginIssuesDurableSession, TestRouter_ValidatesLoginAndRedactsFailures | Go 1.21 / Gin 1.9.1 | Backend | T2 |
| T4 | Require customer identity for the existing list and bound HTTP server lifecycle (~300 lines: 150 source, 150 tests). Operation `listCustomerAppointments`. | `cmd/api/main.go`, `cmd/api/main_test.go`, `internal/adapters/handlers/auth_handler/auth_handler.go`, `internal/adapters/handlers/appointment_handler/appointment_handler.go`, `internal/adapters/repositories/appointment.go` | TestRouter_RejectsUnusableSessions, TestRouter_ProtectsCustomerList, TestRouter_DistinguishesIdentityFromStorageErrors, TestHTTPServer_BoundsAndDrainsRequests | Go 1.21 / Gin 1.9.1 | Backend | T3 |
| T5 | Expose availability for a configured offering and document provisioning (~330 lines: 150 source, 120 tests, 60 docs). Operation `listAvailableSlots`. | `cmd/api/main.go`, `cmd/api/main_test.go`, `internal/core/domain/service/service.go`, `internal/core/domain/service/repository.go`, `internal/core/domain/appointment/appointment.go`, `internal/core/domain/appointment/repository.go`, `internal/core/services/booking_service.go`, `internal/core/services/scheduling.go`, `internal/core/services/scheduling_test.go`, `internal/adapters/repositories/service.go`, `internal/adapters/repositories/user.go`, `internal/adapters/repositories/appointment.go`, `internal/adapters/handlers/appointment_handler/appointment_handler.go`, `documentation/api.md` | TestBookingService_EnumeratesWorkingStarts, TestRouter_ListsOnlyBookableOfferings, TestRouter_ValidatesAvailabilityRequests | Go 1.21 / Gin 1.9.1 | Backend | T4 |
| T6 | Add the atomic appointment writer alongside the transitional writer and prove partial-conflict rollback (~165 lines: 65 source, 100 integration). | `cmd/api/main.go`, `internal/core/domain/appointment/appointment.go`, `internal/core/domain/appointment/repository.go`, `internal/adapters/repositories/appointment.go`, `internal/adapters/repositories/appointment_integration_test.go` | TestAppointmentRepository_RollsBackPartialClaims | Go 1.21 / GORM 1.30.3 | Backend | T5 |
| T7 | Cut over booking to the protected atomic writer and retire the transitional write path (~380 lines: 110 source, 230 tests, 40 docs). Operation `bookAppointment`. | `cmd/api/main.go`, `cmd/api/main_test.go`, `cmd/api/main_integration_test.go`, `internal/core/domain/appointment/repository.go`, `internal/core/services/booking_service.go`, `internal/adapters/repositories/appointment.go`, `internal/adapters/handlers/appointment_handler/appointment_handler.go`, `internal/adapters/handlers/appointment_handler/dto.go`, `README.md`, `documentation/api.md` | TestRouter_BooksAndListsOwnedAppointment, TestRouter_RejectsLegacyAndInvalidBookingRequests, TestRouter_PreventsOverlappingBookings, TestRouter_RejectsLegacyAppointmentOverlap, TestRouter_ClassifiesSQLiteWriteContention, TestRouter_HandlesBookingStorageErrors | Go 1.21 / Gin 1.9.1 | Backend | T6 |

### New files

| New path | Closest existing file | Why it cannot live there |
|---|---|---|
| `internal/infra/database/gorm_client.go` | `internal/infra/database/sqlite_client.go` | Both dialects share these operations, independently of either driver's constructor. |
| `cmd/api/main_test.go`, `cmd/api/main_integration_test.go` | `cmd/api/main.go` | Test production route wiring and auth/booking through the real router. Tagged suite requires both databases. |
| `internal/adapters/repositories/session.go` | `internal/adapters/repositories/user.go` | Session persistence has a separate table, sensitive fields, and an independent lifecycle. |
| `internal/adapters/handlers/http_contract.go` | `internal/adapters/handlers/auth_handler/auth_handler.go` | Request ID, typed error serialization, and strict decode are shared between the sibling handler packages. |
| `internal/core/services/scheduling.go` | `internal/core/services/booking_service.go` | Isolate shared calendar rules from the service's storage orchestration. Keep them in the same package. |
| `internal/adapters/repositories/appointment_integration_test.go` | `internal/adapters/repositories/appointment.go` | Tagged database tests verify rollback and isolation using real drivers. |

Tools required for the implementation gates include golangci-lint, govulncheck, swag, and a disposable PostgreSQL instance. The OpenAPI gate runs Spectral and a structural OpenAPI 3.1 validator first. At integration, verify the HTTP contract against the running server on loopback with ephemeral fixtures. Before T1, checkpoint the mechanical baseline formatting separately. Run `gofmt -l cmd internal` to reproduce the 19 findings, then format precisely that list and verify that the same command reports zero paths. This gate is separate from the behavioral test table. Release only the complete sequence. The two-database gate requires a dedicated disposable PostgreSQL 16 DSN supplied via `YOUMEET_TEST_POSTGRES_DSN`. Tagged suites fail explicitly when it is missing. Use unique private schemas and separate pools, with a file-backed temporary SQLite database. Integration is mandatory for milestone approval at implementation time. Update `documentation/api.md` with parameterized operator provisioning of an existing independent professional and service, the published link, UTC availability examples, and current HTTP/auth behavior. Provision fixtures using both adapters in the release check. Keep the actual commands and arguments aligned to the migrated names in that task.

## Open questions

None for the proposed API-only milestone. Operator provisioning, UTC hours, single active sessions, and support for both databases are planning assumptions for product approval.

## Review log

- 2026-12-11 round 1 · 6.8/10 · corrected the 401 and cache contracts, server and bcrypt requirements, storage failure and contention cases, rollout boundary, call-site trace, and task sizing.
- 2026-12-11 round 2 · 8.2/10 · preserved internationalized login addresses, specified safe registration errors and fixed the existing missing-user behavior in the plan, traced no-store cases to SEC-2, and clarified the 201/409 outcome versus 503 on unavailable storage. Resolved in round 4.
- 2026-12-11 round 3 · 8.6/10 · specified targeted same-email conflict handling, atomic account/profile writes, and a closed registration schema with request and password limits.
- 2026-12-11 round 4 · 9.4/10 · PLAN APPROVED by independent review · 8/8 components reused, extended, or justified · zero open findings. The user approved the plan and API contract on 2026-12-11.
