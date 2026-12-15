# Booking architecture implementation evidence

Baseline `7fc5269`. The mutations below ran in disposable copies with Harness DevKit `break-run.sh`. Every mutation failed its named test, and every restored test passed. The working branch and index were untouched by the mutations.

## T1

- `TestRouter_RejectsLegacyAndInvalidBookingRequests` — removed the baseline minute-modulus check in the booking handler. FAIL: the off-grid request against a mismatched offering expected 400 `invalid_request` and got 404 `offering_not_found`. Restored and passed.
- `TestRouter_ProtectsCustomerList` — bypassed the owner mismatch check. FAIL: the foreign-owner case expected 403 and got 200 with an empty list. Restored and passed.

## T2

- `TestIsBookingGridStart_PreservesQuarterHourAlignment` — made the alignment function always return true. FAIL: the off-grid minute, second and nanosecond cases got true and wanted false. Restored and passed.
- `TestBookingService_EnumeratesWorkingStarts` — changed only availability enumeration to a 30-minute step. FAIL: the expected 09:15, 10:15 and 23:15 starts were missing. Restored and passed.
- `TestRouter_ListsOnlyBookableOfferings` — removed the duration-divisibility check. FAIL: the 17-minute offering expected 404 and got 200. Restored and passed.

## T3

- `TestRouter_BooksAndListsOwnedAppointment` — swapped the keyed professional and service IDs. FAIL: booking expected 201 and got 404. Separately, zeroed the professional ID after the appointment list read. FAIL: GET returned a zero professional ID where the fixture's persisted ID was expected. Each mutation was restored and passed.
- `TestRouter_PreventsOverlappingBookings` — bypassed the incomplete-claim rollback guard. FAIL: each database returned two 201 responses, while the test expected one 201 and one 409. Restored and passed on both under the race detector.
- `TestRouter_HandlesBookingStorageErrors` — changed the retryable storage response from 503 to 500. FAIL: the temporary storage case expected 503 and got 500. Restored and passed.

Independent re-breaks also failed for the off-grid input, owner mismatch, shared grid, keyed IDs and temporary-storage status. The live HTTP contract run on each database returned one 201 and one 409 and saved exactly one appointment.

## Final checkpoint

Harness DevKit returned `M: PASS`. The local run passed format, module verification, vet, lint, build, reachable vulnerability scan, OpenAPI lint/schema/annotation checks, 412 generated API cases, both fuzz campaigns, and Docker SQLite readiness. The full tagged race suite reached 86.0% statement coverage. The concurrent and legacy overlap tests each passed five times on SQLite and five times on PostgreSQL. The OpenAPI contract, Go module files and CI workflow are unchanged.
