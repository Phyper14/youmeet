# First booking verification

All listed tests failed on the stated mutation and passed again after restoring the source. Eight tests that used the repaired startup or database fixtures were rechecked.

## T1

- `TestGormClient_ConflictAndRollback` — broke `internal/infra/database/gorm_client.go:62` to make duplicate insert update instead of ignoring. Failed assertion: gorm_client_integration_test.go:68: ignored conflict affected 1, err = <nil>; want 0, nil. Restored and passed.
## T2

- `TestRouter_RegistersAllExistingRoles` — broke `internal/core/services/auth_service.go:47` to restore bcrypt cost 10. Failed assertion: main_test.go:110: persisted account differs or hash cost = 10: <nil>. Restored and passed.
- `TestRouter_RejectsDuplicateRegistrationAndSanitizesFailures` — broke `internal/adapters/repositories/user.go:52` to ignore zero inserted account rows. Failed assertion: main_test.go:210: same email inserts returned 201 and 201. Restored and passed.
- `TestRouter_PreservesHealthResponses` — broke `cmd/api/main.go:159` to change liveness payload. Failed assertion: main_test.go:262: probe returned 200, {"status":"down"}. Restored and passed.
## T3

- `TestRouter_LoginIssuesDurableSession` — broke `internal/core/services/auth_service.go:98` to store the bearer token in plaintext as the digest. Failed assertion: main_test.go:302: expected persisted SHA-256 digest and one-hour expiry. Restored and passed.
- `TestRouter_ValidatesLoginAndRedactsFailures` — broke `internal/adapters/handlers/http_contract.go:82` to expose raw errors in the response. Failed assertion: main_test.go:392: expected errors and logs to redact sensitive data. Restored and passed.
## T4

- `TestRouter_RejectsUnusableSessions` — broke `internal/core/services/auth_service.go:125` to skip session expiry rejection. Failed assertion: main_test.go:489: expected HTTP 401 unauthorized and challenge "Bearer", got 200 [] with "" (json: cannot unmarshal array into Go value of type handlers.ErrorResponse). Restored and passed.
- `TestRouter_ProtectsCustomerList` — broke `internal/adapters/handlers/auth_handler/auth_handler.go:154` to bypass customer role check. Failed assertion: main_test.go:526: expected HTTP 403 forbidden and challenge "", got 200 [] with "" (json: cannot unmarshal array into Go value of type handlers.ErrorResponse). Restored and passed.
- `TestRouter_DistinguishesIdentityFromStorageErrors` — broke `internal/core/services/auth_service.go:85` to report database lookup failures as bad credentials. Failed assertion: main_test.go:556: expected HTTP 503 unavailable and challenge "", got 401 {"error":"unauthorized","message":"Invalid credentials","request_id":"8ab6bd05-ca3c-4bae-beb6-7c291003b8d1"} with "" (<nil>). Restored and passed.
- `TestHTTPServer_BoundsAndDrainsRequests` — broke `cmd/api/main.go:86` to fall back from header timeout to longer read timeout. Failed assertion: main_test.go:634: header deadline should disconnect incomplete request, got read tcp 127.0.0.1:40982->127.0.0.1:37275: i/o timeout. Restored and passed.
## T5

- `TestBookingService_EnumeratesWorkingStarts` — broke `internal/core/services/scheduling.go:111` to reject starts whose end matches a working window boundary. Failed assertion: scheduling_test.go:96: want starts [2026-12-07 09:15:00 +0000 UTC 2026-12-07 10:00:00 +0000 UTC 2026-12-07 10:15:00 +0000 UTC 2026-12-07 10:30:00 +0000 UTC], got [2026-12-07 09:15:00 +0000 UTC 2026-12-07 10:00:00 +0000 UTC 2026-12-07 10:15:00 +0000 UTC] for duration 30: <nil>. Restored and passed.
- `TestRouter_ListsOnlyBookableOfferings` — broke `internal/adapters/handlers/appointment_handler/appointment_handler.go:176` to expose availability to public caching. Failed assertion: main_test.go:780: want exact available times and a no-store response, got {ProfessionalID:3b5b2832-f54a-4a52-80f2-7ff845f1e2c9 ServiceID:91217a40-3865-4a75-8fa8-6ac7dd8e199e Date:2026-12-07 DurationMinutes:30 StartTimes:[2026-12-07 09:00:00 +0000 UTC 2026-12-07 09:15:00 +0000 UTC 2026-12-07 09:30:00 +0000 UTC]}, headers map[Cache-Control:[public] Content-Type:[application/json; charset=utf-8]]. Restored and passed.
- `TestRouter_ValidatesAvailabilityRequests` — broke `cmd/api/main.go:139` to bypass availability authentication middleware. Failed assertion: main_test.go:918: expected HTTP 401 unauthorized and challenge "Bearer", got 200 {"professional_id":"45a4b417-0926-422f-9474-b1f5289dbd29","service_id":"8c4ccf97-3531-48f8-b945-60a102e496ac","date":"2026-12-07","duration_minutes":30,"start_times":[]} with "" (<nil>). Restored and passed.
## T6

- `TestAppointmentRepository_RollsBackPartialClaims` — broke `internal/adapters/repositories/appointment.go:39` to commit partially inserted claims. Failed assertion: appointment_integration_test.go:78: partial conflict error = <nil>; want slot unavailable. Restored and passed.
## T7

- `TestRouter_BooksAndListsOwnedAppointment` — broke `internal/adapters/handlers/appointment_handler/appointment_handler.go:80` to return legacy HTTP 200 for a new booking. Failed assertion: main_test.go:901: expected fully populated booking, got 200 {"id":"813af03d-fb52-48f2-afd2-c6b9b878bc5a","client_id":"ef11f0de-f5c6-44a0-babc-9a6a2c08e710","professional_id":"b275b984-97f9-4a7b-8a4a-670a6455ac58","service_id":"83a3ff8e-b57b-42f8-b18a-1b64e5c618a3","start_time":"2026-12-07T09:00:00Z","end_time":"2026-12-07T09:30:00Z","status":"scheduled","created_at":"2026-12-07T08:00:00Z"}. Restored and passed.
- `TestRouter_RejectsLegacyAndInvalidBookingRequests` — broke `internal/core/services/booking_service.go:47` to bypass the schedule authorization check. Failed assertion: main_test.go:946: expected HTTP 409 slot_unavailable and challenge "", got HTTP 201. Restored and passed.
- `TestRouter_PreventsOverlappingBookings` — broke `internal/adapters/repositories/appointment.go:39` to stop rejecting competing incomplete claims. Failed assertion: main_integration_test.go:101: expected one 201 and one 409 after both reached first write, got HTTP 201 twice. Restored and passed.
- `TestRouter_RejectsLegacyAppointmentOverlap` — broke `internal/core/services/scheduling.go:68` to skip occupied intervals after loading the schedule. Failed assertion: main_integration_test.go:155: expected only the non-overlapping slot, got 200 {"professional_id":"ffcaba00-e3de-4efb-bab8-b2032f379597","service_id":"698cf715-10b9-4cde-9c8f-2f1b49c15599","date":"2026-12-07","duration_minutes":30,"start_times":["2026-12-07T09:00:00Z","2026-12-07T09:15:00Z","2026-12-07T09:30:00Z"]}. Restored and passed.
- `TestRouter_ClassifiesSQLiteWriteContention` — broke `internal/adapters/handlers/http_contract.go:77` to misclassify SQLite busy errors as internal failures. Failed assertion: main_integration_test.go:185: expected HTTP 503 unavailable and challenge "", got 500 {"error":"internal_error","message":"Unexpected server error","request_id":"b711dcfd-fa59-48e6-9a90-87dd2c4c7e42"} with "" (<nil>). Restored and passed.
- `TestRouter_HandlesBookingStorageErrors` — broke `internal/adapters/handlers/http_contract.go:82` to leak raw storage error text. Failed assertion: main_test.go:1007: expected a matching structured error with no private storage detail. Restored and passed.

## Live HTTP check

The compiled API ran on loopback against a fresh SQLite file and a private PostgreSQL 16.16 schema. On each engine the overlapping requests returned HTTP 201 and HTTP 409 and the two customer appointment lists contained exactly one appointment.

## Quality gates before dependency upgrades

- All seven task checkpoints passed. The sequential run preserved the existing checkout edits and left the diff uncommitted.
- Format, vet, lint, the regular and tagged Go race suites, and all 20 regression mutations passed. The OpenAPI spec passed Spectral, and the generated annotations matched all seven operation IDs and response-status sets.
- Repository-wide statement coverage was 85.0% (494 of 581). Introduced duplication was 0.5%. The repair reused application migrations from the integration tests, consolidated three private-schema fixtures in the integration-only PostgreSQL helper, and exercised the actual startup path.
- The full checkpoint returned `M: FAIL` on `govulncheck` exit 3. The scan reported 33 findings across the Go standard library, `github.com/jackc/pgx/v5`, `golang.org/x/net`, and `golang.org/x/text`. The pinned baseline had the same reported total before implementation. The duplication gate ran independently because the combined command stops on vulnerability failure.

## Approved security upgrade

| Package | Before | Applied | Classification |
| --- | --- | --- | --- |
| Go toolchain | 1.21 module floor, 1.25.3 verifier | 1.26.12 | Security update. The official Docker builder uses the same version. |
| `github.com/jackc/pgx/v5` | v5.6.0 | v5.9.2 | Security update for GO-2026-5004. The target requires Go 1.25.0 or higher. |
| `golang.org/x/net` | v0.21.0 | v0.64.0 | Security update through GO-2026-7052. The target requires Go 1.26.0 or higher. |
| `golang.org/x/text` | v0.21.0 | v0.44.0 | Security update through GO-2026-6629. Selected by `x/net`. |
| `golang.org/x/crypto` | v0.31.0 | v0.60.0 | Pre-v1 minor upgrade required by `x/net`. |
| `golang.org/x/sync`, `golang.org/x/sys` | v0.10.0, v0.28.0 | v0.25.0, v0.50.0 | Transitive upgrades selected by Go's module resolution. |

The batch used patched versions that clear the reachability gate. No application call sites required changes. This covers the password hashing and login behavior in `internal/core/services/auth_service.go` and the PostgreSQL adapter and error classification in `internal/infra/database/postgres_client.go` and `internal/adapters/handlers/http_contract.go`. [Go release history](https://go.dev/doc/devel/release#go1.26.12) · [pgx changelog](https://github.com/jackc/pgx/blob/v5.9.2/CHANGELOG.md) · [x/net release](https://github.com/golang/net/releases/tag/v0.64.0)

The audit also found optional minor upgrades for Gin (v1.9.1 → v1.12.0), UUID (v1.3.0 → v1.6.0), and GORM (v1.30.3 → v1.31.2), plus optional patches for the SQLite C driver (v1.14.22 → v1.14.53) and GORM PostgreSQL adapter (v1.6.0 → v1.6.3). They are outside the authorized vulnerability batch. The GORM SQLite adapter was already current at v1.6.0.

### Release checks after dependency upgrades

- The full release checkpoint returned `M: PASS` with Go 1.26.12 and 85.0% statement coverage. It ran format, vet, lint, both Go race suites, the coverage threshold, the vulnerability check, and the duplication gate. `go mod verify` passed.
- `govulncheck` exited zero with zero reachable vulnerabilities and zero advisories in imported packages. Its verbose output identified two module-only advisories, GO-2026-7038 and GO-2024-2611.
- The deterministic overlap test passed five times on SQLite and five times on PostgreSQL 16.16. A live HTTP replay using the rebuilt binary returned one `201`, one `409`, and one saved appointment on each database.
- Spectral and all seven HTTP annotation operation/status checks passed. Docker built the updated image, and its isolated SQLite container returned a successful readiness response.

## Validation rechecks

- Removing the startup ping context caused `TestHTTPServer_BoundsAndDrainsRequests` to fail at its stalled-handshake assertion. Restoring the context returned the test to green. A separate process-level check measured a 3 ms exit after SIGTERM during a stalled PostgreSQL startup.
- Removing the `Allow` response header caused `TestRouter_PreservesHealthResponses` to fail on both fixed and parameterized routes. Removing the registration response name caused `TestRouter_RegistersAllExistingRoles` to fail.
- Disabling the wrapped PostgreSQL transient error classification and overclassifying permanent errors each caused `TestRouter_HandlesBookingStorageErrors` to fail. The explicit UTC fixture in `TestBookingService_EnumeratesWorkingStarts` still catches a changed interval boundary. These mutations were restored before the green reruns.
- The generative OpenAPI run covered all seven operations and passed 412 cases. The runner allows the documented 400 responses for runtime validation, including the rolling UTC booking horizon. Separate live workflows exercised valid sign-in, availability, booking, conflict, and owner-only appointment listing against both database engines and validated their responses against OpenAPI.

## Code review and rechecks

- The first review scored 5/10 and blocked on the default Compose port exposing plaintext HTTP to reachable interfaces. The quickstart now binds to loopback and the Docker build context uses a source allowlist. A synthetic private-file probe, Docker build, and isolated readiness check passed.
- Targeted tests caught stale availability and booking clocks and PostgreSQL transport errors that returned 500 instead of 503. The fixes passed those tests with the race detector. Generated Swagger now declares the Authorization header scheme for all three protected operations.
- Both review rounds reran the full release checks on the upgraded Go toolchain. The final suite passed with 85.5% coverage, 0.5% introduced duplication, and zero reachable vulnerability findings. Live overlap checks returned one 201 and one 409 on each database, with one appointment stored.
- The final review scored 6/10 and requested changes. All hard gates passed and the Spec findings were closed. The 4,452-line review size and missing raw-JSON fuzz target remain Standards findings.
