# Daymark Backend — Modular Architecture Standard

**Status:** Authoritative Engineering Standard  
**Applies To:** All phases, features, tasks, bug fixes, and refactorings in `daymark-engine`  
**Related Specs:** [TECH_STACK.md](TECH_STACK.md) · [PRD.md](PRD.md) · [AGENTS.md](../AGENTS.md)

> **Core Principle:** One file, one clear responsibility. One package, one cohesive purpose. Reusable logic should have a clear home.

Modular architecture is a permanent development convention in Daymark, not a one-time refactoring exercise. Code is organized by **responsibility and cohesion**—neither dumped into monolithic files nor mechanically fragmented by arbitrary line counts.

---

## 1. Responsibility-Based File Organization

Every Go file must own one clear, cohesive responsibility. Split a file when its responsibilities become distinct enough that reading, testing, or changing one part shouldn't require wading through unrelated concerns.

**Examples within `internal/modules/auth/`:**
- `password.go` — Argon2id password hashing, PHC parsing, policy bounds, and concurrency semaphore.
- `token.go` — Cryptographically random opaque token generation and SHA-256 digesting.
- `csrf.go` — Session-bound HMAC-SHA256 CSRF signing and verification.
- `validation.go` — Auth-specific input normalization/validation and error mapping.
- `session_cache.go` — Redis cache-aside serialization, TTL clamping, and eviction for sessions.
- `session_issuer.go` — Hybrid Web/Mobile session creation, rotation, and reuse revocation.
- `service.go` — High-level authentication business orchestration calling the focused components above.
- `repository.go` — PostgreSQL persistence and transaction choreography (`sqlc` + `pgx`).
- `storer.go` — Authboss v3 `CreatingServerStorer` adapter.
- `handler.go` — HTTP request parsing, status/cookie handling, and response mapping.
- `model.go`, `dto.go`, `mapper.go`, `errors.go` — Domain models, HTTP DTOs, mapping, and domain errors.

**Rules:**
- Do **not** put an entire feature (validation, caching, crypto, orchestration, persistence) into one large file.
- Do **not** split files mechanically just because a file crosses a line count, and do **not** create tiny pass-through wrappers that add indirection without a distinct responsibility.
- Not every module needs every file—create a file only when its responsibility actually exists.

---

## 2. Cohesive Package Organization & Dependency Direction

Packages represent real functional or architectural boundaries:

```text
cmd/ (api, worker)
  └── internal/platform/httpserver/  &  internal/middleware/
        └── internal/modules/<feature>/
              ├── internal/shared/<capability>/     (cross-module, domain-agnostic)
              └── internal/platform/<infra>/        (database, cache, clock, logger, jobs, openapi)
```

**Rules:**
- Keep feature-specific business logic inside its owning `internal/modules/<feature>/` package.
- Business modules must **never** import another module's `repository.go` or internal persistence details; cross-module interaction goes through narrow, explicitly defined contracts.
- `internal/shared/*` must **never** import `internal/modules/*`.
- `internal/platform/*` provides technical infrastructure and must **never** own business rules.
- `internal/middleware/` owns cross-cutting HTTP concerns (auth, authz, rate limiting, CORS, logging, request ID) and depends on modules only through small consumer-defined interfaces.
- Zero circular imports (verifiable via `/graphify` and `go build ./...`).

---

## 3. Reusability Policy

Before writing any new helper, validator, cache wrapper, error mapper, or middleware:

1. **Search first** for an existing implementation in the owning module, `internal/shared/`, and `internal/platform/`.
2. **Reuse** the existing component if it serves the same responsibility (e.g., `internal/shared/validation` for email, IANA timezone, display name, and struct validation; `internal/shared/errors` for `AppError`; `internal/platform/clock` for UTC time).
3. **Extract duplicated logic** when two or more callers share the same responsibility.
4. **Scope placement accurately:**

| Responsibility | Home |
|---|---|
| Feature-specific business rule or helper (e.g., session cache, Argon2id hasher, habit frequency calc) | `internal/modules/<feature>/` |
| Cross-feature, domain-agnostic helper (errors, response envelope, pagination, shared validation) | `internal/shared/<capability>/` |
| Infrastructure client or integration (PostgreSQL/sqlc, Redis, River, slog, clock, HTTP server, OpenAPI) | `internal/platform/<infra>/` |
| Cross-cutting HTTP middleware | `internal/middleware/` |

5. **Keep single-feature helpers private** to their owning module. Never create a global `utils/` directory or turn `internal/shared/` into a dumping ground.

---

## 4. File Naming Convention

Filenames must immediately communicate what the file owns.

- **Prefer descriptive names:** `password.go`, `token.go`, `csrf.go`, `session_cache.go`, `session_issuer.go`, `rate_limit_fallback.go`, `authentication.go`, `authorization.go`, `validation.go`, `pagination.go`.
- **Avoid generic names:** `misc.go`, `common.go`, `helper.go`, `helpers.go`, `util.go`, `utils.go`, `utility.go`.
- Short names (`service.go`, `repository.go`, `handler.go`, `model.go`, `dto.go`, `mapper.go`, `errors.go`) are standard inside `internal/modules/<feature>/` because the package name (`auth`, `user`, `habit`) supplies the domain context.

---

## 5. Go-Specific Modularization Rules

- **Minimal exported surface:** Unexport internal helpers, structs, and constructors by default; export only what other packages actually call.
- **No speculative abstractions:** Do not add interfaces with a single implementation unless required by a consumer boundary, testability seam (e.g., `AuthRepository`, `SessionCache`, `clock.Clock`), or an external contract (e.g., `authboss.Hasher`).
- **Consumer-defined narrow interfaces:** Define small interfaces on the consumer side (e.g., `SessionCache`, `storerBackend`, `SessionVerifier`) rather than giant shared interfaces.
- **Encapsulation:** Keep DB types (`pgtype.*`, `sqlc.*`), Redis key prefixes, and wire DTOs encapsulated inside their owning boundary files.
- **No unnecessary indirection:** Prefer straightforward Go functions and structs over patterns or layers that exist only to look sophisticated.

---

## 6. Mandatory Modularization Workflow for Every Task

Every task—across all phases, whether planned by a human or an AI agent—must follow this three-stage gate:

### Before Implementation
1. Inspect the existing package and file structure (use `graphify-out/` when available).
2. Check for existing reusable components in `internal/shared/`, `internal/platform/`, `internal/middleware/`, and the owning module.
3. Decide which files to create or modify and state the single clear responsibility of each.
4. Separate feature-owned components from genuinely shared components.
5. Confirm dependency direction is acyclic and respects Section 2.

### During Implementation
- Do not pile all task code into one file by default.
- Separate handlers, services, repositories, validators, caching, models, DTOs, and mappers when responsibilities are distinct.
- Reuse existing shared/platform packages instead of duplicating logic.
- Avoid speculative abstractions or premature generalization.
- Follow the naming and Go conventions in Sections 4 and 5.

### After Implementation
- Review every modified/created file to confirm it still has one cohesive responsibility.
- Check for duplicated logic across files or modules.
- Verify no circular or reverse-layer dependencies were introduced.
- Confirm tests pass cleanly (`go vet ./... && go test -count=1 -race ./...`).
- Update specifications if the architecture materially changed.

---

## 7. Future Phase & Task Planning Standard

Every future phase plan and implementation task must bake modular architecture in from the planning stage. Each task should identify:

1. **Target module / boundary** being developed.
2. **Expected files to create or modify** (when reasonably predictable—keep flexible if exact internals are not yet known).
3. **Responsibility of each expected file.**
4. **Existing reusable components** to reuse instead of re-implementing.
5. **Expected package boundaries and dependency direction.**
6. **Testing responsibilities** (unit tests for extracted helpers/services, integration tests for SQL/Redis/HTTP flows).

If a single task introduces multiple distinct responsibilities or a large surface area, split it into smaller, cohesive implementation tasks before coding.

---

## 8. Strict TDD & Refactoring Alignment

Modularization works hand-in-hand with strict Test-Driven Development:

- Define requirement-driven **acceptance criteria** before writing code.
- Write failing tests first (**RED**), verify the failure, write minimal code to pass (**GREEN**), then **REFACTOR** into cohesive files/helpers while keeping the full test suite green.
- Test extracted reusable components independently when they hold meaningful logic (e.g., `internal/shared/validation`, `Argon2Hasher`, `CSRFSigner`, `sessionCacheStore`).
- Preserve existing behavior and business rules during any structural refactoring.
- **Never weaken valid assertions** to accommodate broken or drifted implementation behavior.
