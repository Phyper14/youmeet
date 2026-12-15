# Plan — Independent professional service management

Status: approved · Branch: codex/provider-service-management · Baseline: merged main at 02ddfe0 · Language: Go 1.26.12 and existing Python 3 CI tooling · Tier: Backend · Depth: Full (protected writes)

Gates: existing release gates plus the provider contract run and both-engine provider integration. Enforce existing 85% Go coverage, race suite, SQLite/PostgreSQL overlap tests, lint, build, duplication, reachable-vulnerability scan, OpenAPI lint and validation, and Swagger operation/security parity. Run provider plan spec and falsification sensors as well as the current first-booking sensors.

## Goal

An independent professional can create services, see only services they own, and replace an owned service's name, description and advertised price. The existing operator-provisioned hours are enough to make a new offering bookable. Keep booking claims atomic on SQLite and PostgreSQL.

## Requirements & ACs

- **AC1** — List only owned services, ordered by ascending UUID in pages of at most 50. An empty result is items: [] and next_after: null. All three provider success responses carry Cache-Control: no-store.
- **AC2** — Creation returns 201 and persists a generated service ID, the authenticated professional's profile ID, the submitted details and an eligible duration. Existing weekly hours make the new service visible to customer availability. With no hours, the new offering returns an empty starts list.
- **AC3** — Full replacement of name, description and price returns 200 and changes only those fields. Repeating it has the same resource effect. Missing and foreign services share the same typed 404 and message.
- **AC4** — A provider-created service is bookable on SQLite and PostgreSQL. Replacing its details preserves the existing appointment, its claims, owner and duration. The existing concurrent and legacy overlap checks pass on both engines.
- **SEC-1** — Invalid, missing, expired or replaced sessions return 401 with Bearer challenge. Customers, company accounts, affiliated professionals, and professional accounts without exactly one profile return 403. Owner identity derives from the session account and profile. Foreign rows stay inaccessible.
- **SEC-2** — Apply the shared 4 KiB JSON limit. Reject missing, null, unknown and duplicate fields, malformed JSON, invalid UTF-8, trailing content, owner injection and invalid scalar values with typed 400. Invalid path IDs or cursors return 400.
- **SEC-3** — Return existing sanitized storage errors with request IDs and no application replay. An injected failure after updating details and before commit rolls back the write.

## Out of scope

Editing a published service's duration, archive/delete/deactivate, owner transfer, weekly-hours edits, date exceptions, buffers, time zones, cancellations, payments, UI and company self-service. Operator provisioning continues to use the booking pause. The live-edit gate below also applies to later duration or archive operations.

## Codebase context

[Codebase map](codebase-map.md). Five router calls, three customer bindings, five existing UUID parser callers and one booking projection caller are compatibility surfaces. Three additive provider HTTP operations, no schema change. Existing service CRUD has zero callers and has no owner filter. Booking reads configuration before its existing reservation transaction.

## Reuse Map

| Component | Decision | Evidence |
| --- | --- | --- |
| Identity and profile | Extend role middleware and existing professional repository | internal/adapters/handlers/auth_handler/auth_handler.go:130, internal/adapters/repositories/user.go:115. |
| Provider use case | New owner-specific service | internal/core/services/booking_service.go:18 owns reservation. Existing repository CRUD at internal/adapters/repositories/service.go:21 lacks authorization. |
| Owned storage | Extend scalar projection and GORM adapter | internal/adapters/repositories/service.go:37, internal/infra/database/gorm_client.go:41,95. |
| Duration validation | Extend existing grid policy | internal/core/services/scheduling.go:17,45–46. |
| Provider HTTP | New role-specific adapter, reuse decoder/errors and UUID rule | internal/adapters/handlers/appointment_handler/appointment_handler.go:46,189 and internal/adapters/handlers/http_contract.go:32. |
| Test and CI | Extend real router, integration pools and OpenAPI probes | cmd/api/main_test.go:46, cmd/api/main_integration_test.go:26, .github/ci/openapi.py:15,63. |
| Claims | Reuse existing reservation transaction | internal/adapters/repositories/appointment.go:21–43. |

## Design

### Context

One Go application and existing SQL adapters. Core owns resource authorization and input rules, Gin owns HTTP parsing/status, and repositories enforce owner predicates. UI and orchestration are outside this plan.

### Technology decisions

| Area | Choice | Reason |
| --- | --- | --- |
| HTTP | Go 1.26.12, Gin 1.9.1 and OpenAPI 3.1 | Extend the existing protected routes. |
| Storage | GORM 1.30.3, PostgreSQL 16.16 in CI, go-sqlite3 1.14.22 | Reuse existing data and claim constraint. No migration needed. |
| Contract | Existing Python 3 and Schemathesis 4.35.3 | Preserve first-booking checks and use a separate provider fixture for provider operations. |

### Security architecture

Authentication first, then resolve the independent profile, then parse and validate provider inputs. Derive the owner from the session account and fail closed on duplicate profile rows. Repository reads and updates include the independent owner predicate. Reuse existing secret configuration, request context and error redaction.

| OWASP risk | Mitigation and evidence |
| --- | --- |
| A01 / A07 Access and authentication | Separate professional role, scope every resource call, and reuse bearer expiry. SEC-1, AC1, AC3. |
| A02 Misconfiguration | No-store and bounded request and list size. AC1, SEC-2. |
| A03 / A04 Supply chain and cryptography | Existing module pins, vuln check, digest and login tests. |
| A05 Injection | Bound parameters and fixed update columns. SEC-2. |
| A06 Insecure design | Edit only fields that leave booking eligibility intact. AC3, AC4 and future live-edit gate. |
| A08 Integrity | Same-transaction details update/read-back and existing claim constraint. SEC-3, AC4. |
| A09 / A10 Logging and exceptional conditions | Correlated redacted errors, no body/credentials in logs and no retry after uncertain commit. SEC-3. |

### Component design

- **Identity.** Extract common bearer authentication inside auth_handler while preserving RequireCustomer, CustomerID, customer messages, timeout and existing route semantics. Add RequireProfessional(operation string) gin.HandlerFunc and ProfessionalUserID(context.Context) (uuid.UUID, bool), with a distinct typed context key for the authenticated account UUID. Introduce ProfessionalRepository.FindIndependentByUserID(ctx context.Context, userID uuid.UUID) (uuid.UUID, error), consumed by a narrow interface in the provider service. Query at most two profiles for the user, before filtering company membership, using the request context. Zero, multiple or a non-null company association maps to user.ErrIndependentProfileRequired and typed 403.
- **Owner service.** Add ProviderService.ResolveOwner(ctx context.Context, userID uuid.UUID) (IndependentOwner, error) and its typed calls ListOwnServices(ctx context.Context, owner IndependentOwner, after *uuid.UUID) (service.OwnedPage, error), CreateOwnService(ctx context.Context, owner IndependentOwner, input service.CreateOwnedInput) (service.Owned, error), ReplaceOwnServiceDetails(ctx context.Context, owner IndependentOwner, serviceID uuid.UUID, details service.OwnedDetails) (service.Owned, error). IndependentOwner carries a private profile UUID set only after successful lookup. Reject a zero owner. Profile affiliation remains operator-controlled and its concurrent changes are outside the provider paths.
- **Storage.** Extend the service adapter with a narrow service.OwnedRepository interface. ListOwned(ctx context.Context, professionalID uuid.UUID, after *uuid.UUID, limit int) ([]Owned, error), InsertOwned(ctx context.Context, owned Owned) error and ReplaceOwnedDetails(ctx context.Context, professionalID, id uuid.UUID, details OwnedDetails) (Owned, error). Use a private scalar row for the services table with no legacy array hydration or assignment. Copy the existing CreatedAt timestamp just like the shared GORM create convention: define a persistence-only CreatedAt time.Time with gorm autoCreateTime. Read legacy nullable descriptions through a nullable string and map NULL to an empty response description. The private projection preserves stored timestamps on details replacement. Bind independent_professional_id and ID for list/update as applicable. Extend DBClient with FindIDPage(dest any, limit int) error using fixed ORDER BY id ASC and Limit, and UpdateFields(model any, fields map[string]any) (int64, error) using the already scoped query. The owner update takes a transaction, executes the scoped update first, checks exactly one affected row, reads back under the same predicate and returns after commit. Zero rows maps to service.ErrOfferingNotFound. Read-back error or more than one affected row rolls back. Fixed assigned columns are name, description and price, with zero values included.
- **HTTP.** Add a provider handler and DTOs. ResolveOwner after role middleware and before parsing provider values. Move the unchanged UUID parser to shared handlers.ParseUUID and migrate its five callers. For GET accept zero query values or exactly one after key with a nonempty valid UUID. Use url.ParseQuery and reject malformed, repeated or zero cursors and reject unknown query keys. PUT path uses the same parser. POST/PUT use the exact decoder field allowlist and pointer DTO fields so missing/null differs from empty string or zero price. Wire a third dependency through newRouter and all existing calls. The production composition always supplies a non-nil provider service. Test fixtures unrelated to provider management pass nil for that dependency and omit the provider group. Preserve their existing booking wiring, including the login fixture with nil booking.
- **Rules and paging.** Name has 1–120 raw Unicode code points, trimmed for storage and nonblank afterwards. Description has at most 500 code points and can be empty. Reject NUL in either string. Price is a finite JSON number from 0 to 1,000,000 in the existing advertised-price representation. No billing is performed. Create duration is a base-10 JSON integer literal with no fraction or exponent, in 15–480 and divisible by 15, using a shared core predicate that also replaces the current eligibility expression without changing results. Use database ID ordering, fixed lookahead 51, strict greater-than cursor, maximum 50 returned. Emit the last returned UUID only when a further row exists. Normalize UUID input with the shared parser. Any syntactically valid nonzero UUID is a valid cursor, even if it is absent or belongs to another owner; it is only a sort boundary. Before enabling provider routes on an existing SQLite deployment, verify owned service and profile IDs use canonical UUID text; if violated, hold rollout for a separate reviewed repair.

### Data model

| Type | Fields |
| --- | --- |
| IndependentOwner | private profileID uuid.UUID |
| service.OwnedDetails | Name string, Description string, Price float64 |
| service.CreateOwnedInput | Details OwnedDetails, DurationMinutes int |
| service.Owned | ID uuid.UUID, ProfessionalID uuid.UUID, Details OwnedDetails, DurationMinutes int |
| service.OwnedPage | Items []Owned, NextAfter *uuid.UUID |
| Storage | Existing service schema. New ID generated in core, independent ownership set by profile, legacy association field left alone. Private persistence maps NULL descriptions to empty text and populates created_at on insert. |

### API contracts

| Method and path | operationId | Success | Error statuses |
| --- | --- | --- | --- |
| GET /professionals/me/services | listOwnServices | 200 OwnedServicePage | 400, 401, 403, 500, 503 |
| POST /professionals/me/services | createOwnService | 201 OwnService; CreateOwnServiceRequest | 400, 401, 403, 500, 503 |
| PUT /professionals/me/services/{serviceId}/details | replaceOwnServiceDetails | 200 OwnService; OwnServiceDetailsRequest | 400, 401, 403, 404, 500, 503 |

All use existing bearer and typed Error. Successes are no-store. The [draft OpenAPI](../../../api-spec.yaml) adds these operations without changing existing paths or shared schemas.

### Data flow

```mermaid
flowchart LR
  Provider --> Gin[Provider handler]
  Gin --> Auth[Existing bearer validation]
  Gin --> Owner[Provider service and owner check]
  Owner --> Profiles[Professional profile adapter]
  Owner --> Repository[Owner-scoped service adapter]
  Profiles --> SQL[SQLite or PostgreSQL]
  Repository --> SQL
  Customer --> Booking[Existing booking service]
  Booking --> SQL
```

```mermaid
sequenceDiagram
  participant P as Professional
  participant H as Provider handler
  participant S as Provider service
  participant R as Service adapter
  P->>H: Authorized details replacement
  H->>S: Resolve independent owner from session account
  S-->>H: Owner handle
  H->>S: Submit validated details and service ID
  S->>R: Update owned fields and read back in one transaction
  R-->>H: Committed service through provider service
  H-->>P: 200 and no-store
```

### Edge cases and error handling

401 with Bearer challenge for invalid sessions, 403 for denied role or profile, 400 invalid_request for malformed input, 404 offering_not_found for foreign or absent service ID including unowned rows. An authorized valid service with no hours still exists and returns empty customer availability. Keep existing typed 503/500 mapping and request IDs. After an uncertain create, the owner can check the list before repeating the request. Identical PUT requests have the same resource effect.

### Observability and performance

One bounded profile query and one bounded service query for the list. Input caps and lookahead bound request work. Keep existing deadline and structured errors. Evaluate an owner-and-ID index using representative query plans before growing the page size. No cache or added metrics for this increment.

### Decisions (ADRs)

Keep the modular monolith, derive ownership from session and profile, and use metadata PUT with explicit writable fields. A generic service PATCH would permit bookability changes without a safe execution order. One guarded transaction for future booking-relevant writes is preferable to making duration and schedule independent network decisions. Numeric price is advertised metadata with its existing meaning.

## Before live availability edits

These are release conditions for a separately reviewed increment. Provider create/list/details does not enable live schedule writes.

1. **Decide booking-versus-edit semantics.** Preserve existing appointments and claims. A booking that wins the guard can commit and remains valid after a later edit. An edit that wins forces the next booking to check fresh hours. A now-unavailable start within the existing horizon returns 409. Availability GET remains advisory. Lock or deadline failures return typed 503 without replay and leave no partial write.
2. **Migrate and cut over with writers paused.** Before exposing the first live edit endpoint, add a versioned, additive per-professional guard table (professional_id primary key), prove upgrade preserves appointments and claims on both engines, and deploy the guard-aware booking writer. Pause booking writes and retire all legacy/bypass writers, including direct operator SQL, before enabling edits. Rollback disables provider edits and retains guard-aware writers, or pauses writes until a compatible writer returns.
3. **Use the same guard and transaction.** The next plan should realize a transaction-scoped per-professional upsert as the first statement on each booking and booking-affecting write. Use the existing conflict-aware insert with a fixed owner key and an update on conflict so PostgreSQL holds a row lock through commit. Use PostgreSQL Read Committed and obtain the guard before subsequent reads. The first write acquires SQLite's write transaction; the pinned SQLite adapter drops SELECT FOR UPDATE. Re-read offering, hours and existing occupancy through the same transaction handle before writing appointment and claims. Provider edits, future duration/archive changes, and any operator writers must take the same guard. Keep the unique bucket constraint as the overlap arbiter.
4. **Prove safety before enablement.** Use independent pools and deterministic barriers before the guard to exercise both orderings, failed edit rollback, stale availability results and bounded lock failures. Assert owner isolation and actual stored schedule, appointment and claims on both engines. Maintain the legacy and concurrent overlap tests. Keep the initial live-hours design in UTC to match the existing contract. If a later milestone introduces local time, decide time-zone and daylight-saving transition rules before coding.

[PostgreSQL 16 isolation](https://www.postgresql.org/docs/16/transaction-iso.html) · [PostgreSQL locks](https://www.postgresql.org/docs/16/explicit-locking.html) · [SQLite transactions](https://sqlite.org/lang_transaction.html) · [GORM transaction handles](https://gorm.io/docs/transactions.html)

## Existing behaviour

| Behavior | Source | Disposition |
| --- | --- | --- |
| Customer auth, ownership, error and wire rules | cmd/api/main.go:147–149 and api-spec.yaml | Preserve. |
| Independent offering and duration eligibility | internal/core/services/scheduling.go:40–68 | Preserve. |
| Atomic claims, legacy rows and two-engine overlap | internal/adapters/repositories/appointment.go:21–43 | Preserve. |
| Operator booking pause | documentation/api.md:74–85 | Preserve for booking-sensitive changes. |

## Test Case table

| Test Name | Input / Precondition | Expected Observable Result | AC | Why It Matters | Falsified By |
| --- | --- | --- | --- | --- | --- |
| TestRouter_ListsOnlyOwnedServices | Independent provider with 51 owned rows and interleaved foreign and unowned rows, plus an owner with none. Include an owned legacy row with NULL description. | Exact first 50 owned IDs, cursor leads to final owned row, then null; use an absent UUID between owned IDs and verify continuation starts after that value. Empty owner gets [] and null. Legacy NULL description appears as empty text. No-store. | AC1, SEC-1 | Protects paging and isolation in persisted data. | Drop owner predicate and see a foreign row in the list. |
| TestRouter_RejectsIneligibleProviderSessions | GET using a shared test fixture table of missing, malformed, expired and replaced sessions, customer and company roles, missing and duplicate profiles, and affiliated professional. | 401 and challenge or typed 403, with no service data. | SEC-1 | Proves separate bearer, role and profile gates. | Return the first profile on ambiguous input and get 200. |
| TestRouter_RejectsInvalidServiceCursor | Unknown query, repeated, blank, malformed, nil UUID. | Typed 400 and no items. | SEC-2 | A cursor cannot broaden listing. | Ignore repeated after and get 200. |
| TestRouter_CreatesOwnedService | Real independent provider, valid minimum and maximum duration, trim name, empty description, zero price. | 201 with no-store, distinct generated IDs, correct durable owner/details and duration, and a nonzero created_at on each stored row. | AC1, AC2 | Proves owner derivation and both duration edges. | Store account UUID instead of profile UUID. |
| TestRouter_RejectsInvalidOwnedServiceCreation | Apply T1 denial fixture table to POST using otherwise valid bodies. For an eligible actor, assert missing/null/unknown/duplicate keys, bad/trailing encoding, invalid scalars and owner fields, 121-code-point name, 501-code-point description, blank name, NUL, and duration literals 15.0 / 1.5e1. Pad a separate valid body with ASCII whitespace to fixed literal sizes 4096 and 4097. | Each denied auth case returns 401 with challenge or 403, without mutation. Invalid data returns typed 400 and no rows. The 4096-byte body yields 201; 4097 yields 400 with no new service. | SEC-1, SEC-2 | Mass assignment and input cap cannot reach storage. | Raise only the decoder body cap and see the otherwise valid 4097-byte body succeed. |
| TestRouter_ReplacesOnlyOwnedServiceDetails | Real owner, foreign and missing IDs, invalid path, empty description, zero price and repeat. Include missing/null/duplicate/extra DTO fields, owner and duration keys, invalid UTF-8, trailing JSON and an otherwise valid body padded with ASCII whitespace to literal 4097 bytes. An independent valid 4096-byte fixture succeeds. Each T1 denial fixture also targets a real service ID using an otherwise valid PUT body, with no state changes. | 200 no-store only for valid owner; durable permitted fields change without changing duration/owner/legacy field. Foreign/missing share 404, invalid input gives 400. Denied sessions return 401 with challenge or 403 and leave the target row unchanged. | AC1, AC3, SEC-1, SEC-2 | Validates ownership on the real write and limits fields. | Remove owner predicate and observe foreign update. |
| TestRouter_MapsProviderStorageFailures | In the first case inject a transient error inside the transaction callback before the update. In the second case inject a read-back failure after the scoped update but before commit. Count transaction callback entries and assert durable row state in each case. | Sanitized 503/500 with request ID matching log; persisted details unchanged. The observed mutation attempt count is one in each failure fixture. | SEC-3 | Typed failures and rollback prevent leakage and partial update. | Change status mapping and see 503 become 500. Separately treat read-back error as success in transaction and see changed fields in storage. |
| TestRouter_ProviderServiceLifecycleOnBothDatabases | Create through Gin on SQLite and PostgreSQL, view availability before and after fixture hours, book, replace details and reread appointment and claims. | Empty starts before hours, eligible slots after hours, same committed booking and claims after details update. | AC2, AC4 | Proves new provider workflow reaches existing booking path on both engines. | Persist nil owner at creation and observe missing customer availability after provisioning. |
| TestRouter_PreventsOverlappingBookings | Reuse existing two-pool concurrent test. | One 201, one 409, one persisted appointment and complete claims. Retry is 409. | AC4 | Keeps database overlap guarantee. | Bypass short-claim rollback for a disposable falsification. |
| TestRouter_RejectsLegacyAppointmentOverlap | Reuse existing off-grid scheduled appointment fixture with no claims on both engines. | Overlapping start is absent from availability. A direct request for it returns 409 and preserves exactly the existing appointment without claims. | AC4 | Protects historical bookings across the provider milestone. | Clear the occupied intervals in booking after schedule lookup, leaving availability unchanged. Confirm the attempted overlap returns 201 instead of 409. |

## Tasks

Paths below are rooted at the repository. T1–T3 each build and run focused tests plus existing customer regressions. T1 builds the reusable denial fixture matrix; T2 and T3 apply it to their own mutation routes under their own test rows. Full contract/annotation gate runs on the integrated T4 tree with all three draft operations implemented.

| ID | Task | Files | Test rows | Language | Tier | Depends on |
| --- | --- | --- | --- | --- | --- | --- |
| T1 | Deliver listOwnServices with role/profile resolution and paging, about 200 production lines. | cmd/api/main.go, cmd/api/main_test.go, internal/adapters/handlers/auth_handler/auth_handler.go, internal/adapters/handlers/http_contract.go, internal/adapters/handlers/appointment_handler/appointment_handler.go, internal/adapters/handlers/provider_handler/provider_handler.go, internal/adapters/handlers/provider_handler/dto.go, internal/core/domain/user/user.go, internal/core/domain/service/service.go, internal/core/domain/service/repository.go, internal/core/services/provider_service.go, internal/adapters/repositories/user.go, internal/adapters/repositories/service.go, internal/adapters/repositories/db_interface.go, internal/infra/database/gorm_client.go | TestRouter_ListsOnlyOwnedServices, TestRouter_RejectsIneligibleProviderSessions, TestRouter_RejectsInvalidServiceCursor | Go | Backend | none |
| T2 | Deliver createOwnService with shared duration rule, about 100 production lines. | cmd/api/main.go, cmd/api/main_test.go, internal/adapters/handlers/provider_handler/provider_handler.go, internal/adapters/handlers/provider_handler/dto.go, internal/core/domain/service/service.go, internal/core/domain/service/repository.go, internal/core/services/provider_service.go, internal/core/services/scheduling.go, internal/adapters/repositories/service.go | TestRouter_CreatesOwnedService, TestRouter_RejectsInvalidOwnedServiceCreation | Go | Backend | T1 |
| T3 | Deliver replaceOwnServiceDetails with owner-scoped update and read-back, about 130 production lines. | cmd/api/main.go, cmd/api/main_test.go, internal/adapters/handlers/provider_handler/provider_handler.go, internal/adapters/handlers/provider_handler/dto.go, internal/core/domain/service/repository.go, internal/core/services/provider_service.go, internal/adapters/repositories/service.go, internal/adapters/repositories/db_interface.go, internal/infra/database/gorm_client.go | TestRouter_ReplacesOnlyOwnedServiceDetails, TestRouter_MapsProviderStorageFailures | Go | Backend | T2 |
| T4 | Connect two-engine proof and positive provider contract checks, about 80 production/CI lines. | cmd/api/main_integration_test.go, documentation/api.md, .github/ci/openapi.py, .github/ci/schemathesis.toml, .github/workflows/release-checks.yml | TestRouter_ProviderServiceLifecycleOnBothDatabases, TestRouter_PreventsOverlappingBookings, TestRouter_RejectsLegacyAppointmentOverlap | Go, Python 3 | Backend | T3 |

Retain existing generated checks with the customer fixture and exclude ProviderServices. Then register/log in an independent professional and run deterministic create/list/replace success with its returned ID and the generated suite filtered to ProviderServices using that token. Extend the existing Python request helper with keyword-only method, token and expected_status parameters defaulting to None. Keep its JSON return and every existing positional caller. For the new calls, explicitly assert 201 for creation and 200 for list and replacement before generation. Keep the same CI fixture isolation. In .github/ci/schemathesis.toml, add operation-specific positive_data_acceptance allowances for HTTP 400 only on createOwnService and replaceOwnServiceDetails, keeping default allowed statuses and every other check. The runtime-only rules include integer spelling, the body cap, and Go whitespace normalization. Deterministic provider fixtures still require 201/200/200. Keep the existing DevKit checks. In the same CI sensor step, use the existing verify and test_files variables with the following new plan paths. The implementation must add evidence before this integrated gate runs.

```bash
provider_plan=docs/plans/provider-service-management/plan.md
bash "$verify/spec-coverage.sh" "$provider_plan" "${test_files[@]}"
bash "$verify/falsification.sh" docs/plans/provider-service-management/evidence.md "$provider_plan"
```

 Re-run concurrent and legacy overlap checks five times per engine.

### New files

| New path | Closest existing file and reason |
| --- | --- |
| internal/adapters/handlers/provider_handler/provider_handler.go and dto.go | The appointment handler owns customer operations. Provider role and owner contracts warrant a separate adapter. |
| internal/core/services/provider_service.go | The booking service owns customer reservations. Provider ownership and metadata mutations are a separate application responsibility. |
| docs/plans/provider-service-management/evidence.md | Implementation evidence for this plan has separate test rows from first booking. |

## Open questions

None for the proposed create/list/details scope. The user approved the scope, contract and tasks on December 15, 2026. Live edits have a separate design and release gate.

## Review log

- December 15, 2026 · Round 1, 7.5/10. Resolved cursor semantics, integer spellings, fixed-size JSON tests, all-route denial evidence, storage timestamp/null mapping and no-replay checks. Added operation IDs and exact CI sensor wiring.
- December 15, 2026 · Round 2, 9.0/10. Independent plan gate passed. Clarified the precise replay counter observation point. Human approval pending.
- December 15, 2026 · User approved the plan and OpenAPI. Implement T1–T4 with both-engine proof. Leave live availability edits disabled and preserve the twelve local exclusions.
