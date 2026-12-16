# Provider service management implementation evidence

Baseline `02ddfe0`. Harness DevKit's `break-run.sh` applied each mutation in a disposable checkout. Each named assertion failed and passed after restoration.

## T1

- `TestRouter_ListsOnlyOwnedServices` — removed the list owner predicate. FAIL when the first page contained foreign IDs and changed the cursor. Restored and passed.
- `TestRouter_RejectsIneligibleProviderSessions` — permitted the first profile on an ambiguous account. FAIL when the duplicate-profile case returned 200 instead of 403. Restored and passed.
- `TestRouter_RejectsInvalidServiceCursor` — allowed repeated `after` values. FAIL when the repeated cursor returned 200 instead of 400. Restored and passed.

## T2

- `TestRouter_CreatesOwnedService` — substituted the authenticated account UUID for the independent profile UUID. FAIL when the response owner had the account UUID where the profile UUID was expected. Restored and passed.
- `TestRouter_RejectsInvalidOwnedServiceCreation` — raised the JSON cap from 4096 to 4097 bytes. FAIL when the 4097-byte request returned 201 instead of 400. Restored and passed.

## T3

- `TestRouter_ReplacesOnlyOwnedServiceDetails` — dropped the owner predicate from the replacement query. FAIL when a foreign update returned 200 instead of 404. Restored and passed.
- `TestRouter_MapsProviderStorageFailures` — returned 500 for the transient failure. FAIL when the response status was 500 and the test expected 503. Separately, moved the read-back error outside the transaction so the API still returned 500 after committing. FAIL when the persisted service had the replacement details and the test expected the original details. Both mutations were restored and passed.

## T4

- `TestRouter_ProviderServiceLifecycleOnBothDatabases` — persisted a nil owner at creation while preserving the response owner. FAIL when availability after hours were provisioned returned 404 instead of 200 on SQLite and PostgreSQL. Restored and passed on both engines.
- `TestRouter_PreventsOverlappingBookings` — bypassed the incomplete claim rollback. FAIL when each engine returned two 201 responses instead of one 201 and one 409. Restored and passed on SQLite and PostgreSQL.
- `TestRouter_RejectsLegacyAppointmentOverlap` — cleared scheduled intervals in the booking path after loading the schedule. FAIL when each engine accepted an overlapping request with 201 instead of 409. Restored and passed on SQLite and PostgreSQL.

The independent re-breaks also failed their intended assertions. They covered owner-scoped listing, repeated cursors, create ownership, the 4097-byte limit on both writes, transient error status, and concurrent overlap on both engines.

## Final checkpoint

Harness DevKit returned `M: PASS` with all four tasks done. Local release checks passed for formatting, modules, vet, lint, build, reachable vulnerabilities, OpenAPI 3.1 and Swagger parity, the tagged race suite, both JSON decoder fuzz targets, Docker readiness, and the pinned public DevKit sensors. Introduced duplication measured 0.3% against the 3% limit. Coverage was 86.5%. The vulnerability scan reported zero reachable vulnerabilities and one module-only advisory. Docker reported warnings for the existing `.dockerignore` directory patterns and the container reached SQLite readiness.

The provider lifecycle, concurrent overlap, and legacy overlap tests each passed five times on SQLite and five times on PostgreSQL 16.16. OpenAPI checks confirmed 201/200/200 for the provider create/list/replace probes, plus 412 generated customer cases and 220 generated provider cases. The approved OpenAPI file retained its checksum, and the seven existing paths, 17 existing schemas, and bearer security definition were preserved. A signed-in provider's attempts to write availability returned 405 on the existing read route and 404 on the prospective provider edit route.

The CI sensor identified subprocess calls in the disposable contract runner and the existing server goroutine as review candidates. The subprocess calls use argument lists and CI-provided executable paths. The 12 excluded local files retained their checksums. The working branch remained at `02ddfe0` with an empty index.
