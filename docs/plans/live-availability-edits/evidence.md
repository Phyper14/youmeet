# Live availability edits — implementation evidence

Baseline `fd69f2f`. Harness DevKit applied mutations in disposable copies. Each named assertion failed under the integration tag and race detector, then passed after the original source bytes were restored. Database-backed cases ran on SQLite and PostgreSQL.

## T1

- `TestScheduleGuard_UpgradesAndSerializes` — changed guard upsert to DO NOTHING (`internal/adapters/repositories/schedule_guard.go:42`). FAIL — “first writer failed to acquire guard: professional schedule write: database transaction: acquire professional schedule guard: expected one affected row, got 0” (`main_integration_test.go:119`). Restored and passed. Independently omitted guard migration (`cmd/api/main.go:119`), resulting in the same test reporting a missing `professional_schedule_guards` table on both engines, then GREEN after restoration.

## T2

- `TestRouter_PreventsOverlappingBookings` — bypassed persisted occupancy and accepted a short claim insert together (`internal/core/services/booking_service.go:71`, `internal/adapters/repositories/appointment.go:65`). FAIL — “expected one 201 and one 409 after both reached first write, got 201 [body] and 201 [body]” (`main_integration_test.go:235`). Restored and passed.
- `TestRouter_RejectsLegacyAppointmentOverlap` — bypassed persisted occupancy (`internal/core/services/booking_service.go:71`). FAIL — “expected HTTP 409 slot_unavailable and challenge "", got 201” (`main_integration_test.go:295`). Restored and passed.
- `TestAppointmentRepository_RollsBackPartialClaims` — accepted a short claim insert (`internal/adapters/repositories/appointment.go:65`). FAIL — “expected slot unavailable for a partial conflict, got nil” (`appointment_integration_test.go:88`). Restored and passed.
- `TestRouter_HandlesBookingStorageErrors` — mapped temporary storage failure to HTTP 500 (`internal/adapters/handlers/http_contract.go:101`). FAIL — “expected HTTP 503 unavailable and challenge "", got 500” (`main_test.go:1219`). Restored and passed.

## T3

- `TestWeeklyAvailability_ConditionalReplacement` — ignored stale expected revision (`internal/adapters/repositories/weekly_availability.go:67`). FAIL — “expected one canonical replacement and one stale conflict” (`weekly_availability_integration_test.go:220`). Restored and passed.
- `TestWeeklyAvailability_RollsBackAndTimesOut` — swallowed error after deleting existing windows inside transaction (`internal/adapters/repositories/weekly_availability.go:71`). FAIL — “expected original week and revision, got {Revision:0 Windows:[]} and <nil>” (`weekly_availability_integration_test.go:286`). Restored and passed.

## T4

- `TestRouter_ProtectsWeeklyAvailability` — enabled unset/false configuration (`cmd/api/main.go:56`). FAIL — “configuration unset must disable availability: enabled=true, error=<nil>” (`main_test.go:1849`). Restored and passed.
- `TestRouter_ReplacesWeeklyAvailability` — admitted overlapping windows (`internal/core/services/weekly_availability.go:96`). FAIL — “expected HTTP 400 invalid_request and challenge "", got 200” (`main_test.go:1954`). Restored and passed.

## T5

- `TestRouter_LiveAvailabilityBookingOrderings` — used schedule loaded before acquiring booking write guard (`internal/core/services/booking_service.go:56`). FAIL — “expected HTTP 409 slot_unavailable and challenge "", got 201” (`main_integration_test.go:578`). Restored and passed.
- `TestRouter_LiveAvailabilityLockBudget` — retried one failed replacement (`internal/adapters/repositories/weekly_availability.go:89`). FAIL — “expected one attempt and a sanitized message, got 2” (`main_integration_test.go:647`). Restored and passed. Also mapped HTTP 503 to 500 independently, failing the 503 assertion on both engines, then GREEN after restoration.

The implementation session independently reapplied ten mutations across the five tasks. Every intended assertion failed and each disposable source file matched its original hash after restoration.

## Release checkpoint

Harness DevKit returned `M: PASS`. The tagged race suite reached 86.9% statement coverage. Booking-first, edit-first and held-lock cases each passed five times on SQLite and five times on PostgreSQL. Rollback after deletion and after insertion passed on both engines. The release run also passed OpenAPI, Swagger and generated HTTP contract checks on both databases, shared JSON fuzzing, workflow lint, Docker readiness and the public DevKit sensors.

With the feature flag unset, authenticated provider GET and PUT both returned 404 on SQLite and PostgreSQL. The approved OpenAPI digest matched and the 17 excluded files retained their original contents.

## Review regression evidence

- The compiled API probe passed with the availability flag unset and false. Forcing service creation while preserving the flag parser produced HTTP 200 instead of 404 and failed the probe.
- The generated availability schemas passed parity. Mutating the generated windows type or deleting the projected `maxItems` failed the schema assertion. The restored artifact passed.
- The `owner_mismatch` cases in `TestWeeklyAvailability_ConditionalReplacement` failed on both engines when the transaction owner recheck was removed. Both engines passed after restoration and preserved both weeks and revisions.
- `FuzzWeeklyAvailabilityWindowJSON` caught replacing the nested strict decoder with standard binding. Null, missing, duplicate, unknown and invalid UTF-8 seeds failed. Restoring the decoder cleared every seed and the fuzz campaign.
