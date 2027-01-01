# AI Development Instructions — Daymark Engine (`daymark-engine`)

This file defines mandatory operating rules for AI coding agents working in this repository. Follow these rules automatically on every task, phase, bug fix, and refactoring without relying on prior conversation history.

---

## 1. Authoritative Specifications (Read Before Coding)

Do not guess conventions or duplicate rules. Always consult the authoritative source of truth:

| Topic | Authoritative Document |
|---|---|
| Modular architecture, file/package organization, reusability, naming, Go rules, task-planning standard | [specs/MODULAR_ARCHITECTURE.md](specs/MODULAR_ARCHITECTURE.md) |
| Tech stack, database/sqlc/Goose, Redis, Authboss v3, River, API/OpenAPI, logging, testing | [specs/TECH_STACK.md](specs/TECH_STACK.md) |
| Product scope, functional & non-functional requirements | [specs/PRD.md](specs/PRD.md) |

---

## 2. Mandatory Modular Architecture Rules

Modular architecture ([specs/MODULAR_ARCHITECTURE.md](specs/MODULAR_ARCHITECTURE.md)) is **mandatory, not optional**, for every task in every phase:

- **Inspect before creating:** Examine existing packages, files, and `graphify-out/` (if present) before adding new files or packages.
- **Reuse before writing:** Search the owning module, `internal/shared/`, and `internal/platform/` before creating a new helper, validator, cache wrapper, or middleware. Never create a global `utils/` dumping ground.
- **One file, one responsibility:** Separate handlers, services, repositories, validators, caching, models, DTOs, and mappers when responsibilities are distinct. Never dump an entire feature into one large file.
- **Cohesive packages & clean dependencies:** Keep feature logic inside `internal/modules/<feature>/`; never import another module's `repository.go`; never let `internal/shared/` depend on `internal/modules/`; avoid circular imports.
- **Descriptive naming:** Use responsibility-based filenames (`session_cache.go`, `password.go`, `validation.go`). Avoid generic names (`misc.go`, `common.go`, `helper.go`, `utility.go`).
- **No over-engineering:** Follow idiomatic Go—keep exports minimal, introduce interfaces only at real consumer/test boundaries, and never split files mechanically by line count.
- **Preserve decisions:** Do not alter finalized business requirements, security invariants, or approved architectural choices unless explicitly requested.

Follow the **Before / During / After Implementation** modularization checklist in [specs/MODULAR_ARCHITECTURE.md §6](specs/MODULAR_ARCHITECTURE.md#6-mandatory-modularization-workflow-for-every-task) on every task.

---

## 3. Task Planning Standard

When creating or updating any phase or task plan (human- or AI-authored), follow [specs/MODULAR_ARCHITECTURE.md §7](specs/MODULAR_ARCHITECTURE.md#7-future-phase--task-planning-standard): identify target module, expected files and their responsibilities, existing reusable components, package boundaries/dependencies, and testing responsibilities. Split multi-responsibility tasks into smaller cohesive steps.

---

## 4. Strict TDD, Security, and Verification

- **Strict TDD:** Acceptance criteria → failing tests (**RED**) → verify RED → minimal implementation (**GREEN**) → **REFACTOR** while staying green. Never weaken valid tests to fit broken code.
- **Security by default:** Parameterize all SQL (`sqlc`), validate all external inputs at boundaries, never log secrets/tokens/passwords, enforce authentication and ownership (IDOR protection) on every protected resource, and preserve timing-safe/uniform auth errors.
- **Evidence before completion:** Before claiming any task is complete, run fresh verification commands (`sqlc compile`, `go vet ./...`, `go test -count=1 -race ./...`, and integration/build checks where applicable) and report observed results.
