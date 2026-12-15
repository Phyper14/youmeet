# Codebase map — Booking architecture

Mapped December 14, 2026 · Base `7fc526917a39008eec4af28cb94f95890e76676b` · Scope `cmd/api`, booking core, HTTP handlers, reservation adapter, OpenAPI, release checks, and operator docs.

Blast radius: 4 existing symbols to edit · 6 direct Go calls or route bindings · 1 indirect HTTP test helper · 4 internal rule or wire consumers · 3 test files · 2 HTTP operations and 1 database invariant covered. Consumer contracts stay stable.

## Blast radius

| Existing symbol | Caller or rule consumer | Contract in force |
| --- | --- | --- |
| HTTP `Handler.BookAppointment` | `cmd/api/main.go:147` | POST binds customer middleware and the handler. |
| HTTP `Handler.BookAppointment` | `cmd/api/main_test.go:1008` · `sendBooking` | Sends through the real Gin router. Both unit-fixture and tagged integration tests use it. |
| HTTP `Handler.BookAppointment` | `api-spec.yaml:102` · `bookAppointment` | Existing documented statuses, request fields and bearer auth. |
| Core `BookingService.BookAppointment` | `internal/adapters/handlers/appointment_handler/appointment_handler.go:69` | Only direct production invocation. It passes customer, professional, service UUIDs, then the UTC start. |
| Core `bookableSchedule.allows` | `internal/core/services/booking_service.go:47` | Evaluates the freshly sampled clock after schedule reads. A rejected start inside the valid horizon returns the existing conflict error. |
| Core `bookableSchedule.allows` | `internal/core/services/scheduling.go:139` | Filters each enumerated start with the same half-open overlap test. |
| Core `BookingService.loadSchedule` | `internal/core/services/booking_service.go:42` · `BookAppointment` | Reads existing eligibility and duration before evaluating and writing a booking. |
| Core `BookingService.loadSchedule` | `internal/core/services/scheduling.go:132` · `ListAvailableSlots` | Reads the same offering using the same duration bounds and divisibility rule. |
| Internal grid rule | `internal/core/services/scheduling.go:138` · `ListAvailableSlots` | Advances in 15-minute steps. The second HTTP surface is `api-spec.yaml:67`. |
| Internal grid rule | `internal/core/services/booking_service.go:55` · `BookAppointment` | Preallocates the claim slice and advances by the grid at line 56. |
| Internal grid rule | `api-spec.yaml:207` · `UTCStart` | Canonical UTC minute set. The duration schema also documents a 15-minute multiple at line 259. |

The count groups the claim capacity and loop as one consumer and the grid schemas as one consumer. The four edited existing symbols are the HTTP handler, the core booking method, the schedule loader and the scheduling predicate. The two wire rows and two grid-consumer rows are dependencies rather than direct Go calls. The existing grid constant and the enumerator retain their interfaces. Second-order effects include both booking route integration cases at `cmd/api/main_integration_test.go:64,136`, availability at `cmd/api/main_test.go:897`, and the claim rollback behavior at `internal/adapters/repositories/appointment.go:30`. No direct core booking calls were found in tests.

## Reusable symbols

| Evidence | What exists |
| --- | --- |
| `internal/core/services/scheduling.go:17,104` · `bookingGrid`, `bookableSchedule.allows` | Grid definition and shared schedule policy. |
| `internal/core/services/scheduling.go:40,127` · `loadSchedule`, `ListAvailableSlots` | Offering and calendar reads, slot enumeration. |
| `internal/adapters/handlers/appointment_handler/appointment_handler.go:49,55,62` | Session-derived customer, strict decoder, and wire timestamp layout. |
| `internal/adapters/repositories/appointment.go:21` · `CreateAppointmentWithClaims` | Database transaction for appointment and bucket claims. |

## Prior art

| Evidence | What exists |
| --- | --- |
| `cmd/api/main_test.go:1043` | Existing happy path already verifies the persisted UUID mapping, times, owner list and two claims. |
| `cmd/api/main_test.go:1079` | HTTP invalid-input and role matrix covers off-grid values and rejects caller-supplied customer IDs. |
| `internal/core/services/scheduling_test.go:59` | UTC schedule, half-open intervals and day horizon are already characterized with a fixed clock. |

## Conventions

| Evidence | Convention |
| --- | --- |
| `internal/core/domain/auth/auth.go:31` · `NewAccount` | Named input carries values that belong to a single operation. |
| `internal/core/services/booking_service.go:26,43` | Constructor injection and wrapped errors. |
| `internal/adapters/handlers/appointment_handler/appointment_handler.go:69` | Handler translates request values and domain errors at the HTTP boundary. |

## Extension points

| Evidence | Seam |
| --- | --- |
| `internal/core/services/scheduling.go:104` | Core alignment predicate is the natural authority for the HTTP grid check. The handler currently checks minute modulus separately at line 64. |
| `internal/core/services/booking_service.go:36` | Booking method is the existing application entry point. |
| `internal/core/domain/appointment/repository.go:10` | Repository interface already expresses transactional claim creation. No replacement store is needed. |

## Contracts in force

| Evidence | Contract |
| --- | --- |
| `api-spec.yaml:102,207` · `internal/adapters/handlers/appointment_handler/appointment_handler.go:62` | Canonical UTC string with zero seconds and a 15-minute minute value. Invalid input is rejected before lookup. |
| `internal/adapters/handlers/auth_handler/auth_handler.go:130` · `internal/adapters/handlers/appointment_handler/appointment_handler.go:107` | Customer bearer session and matching owner for listing. |
| `internal/core/domain/appointment/appointment.go:23` · `internal/adapters/repositories/appointment.go:30` | Unique professional and bucket start. Appointment and claims commit or roll back together. |
| `documentation/api.md:74,85` | Operator associates independent offerings and weekly hours. Booking writes are paused during configuration edits. |
| `internal/core/domain/service/service.go:16` · `internal/core/services/scheduling.go:45,53` | One independent owner is bookable. Company affiliations require future policy work. |

## Test conventions

| Evidence | Convention |
| --- | --- |
| `cmd/api/main_test.go:1079` | Real Gin router, SQLite fixture and frozen clock. Assert status, error code and resident rows. |
| `internal/core/services/scheduling_test.go:59` | In-package pure schedule tests with fixed UTC times. |
| `cmd/api/main_integration_test.go:64,136` · `.github/workflows/release-checks.yml:114` | Tagged tests target both engines. Release CI counts five passes per engine for concurrent and legacy overlap. |
