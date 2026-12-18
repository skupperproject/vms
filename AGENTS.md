# SkupperVMS — Agent Guide

This file provides guidance to AI coding agents working in this repository.

## Project Overview

SkupperVMS is a multi-tenant Virtual Application Network (VAN) management system: a pnpm monorepo with an API server (`components/api-server`), a React console (`components/console`), and shared modules (`modules/`).

## Deprecated components

These paths are historical. Do not search, read, or cite them unless the user explicitly asks how the legacy controllers, the previous architecture, or the old deployment worked:

- `components/management-controller` (including its `AGENTS.md` and tests)
- `components/site-controller` (including its `AGENTS.md` and tests)
- `docs/notes/`
- `charts/management-server`
- `charts/helmfile` (including `resources/db-setup.sql`)

Current behavior is only what `components/api-server`, `components/console`, and `modules/` implement. The root `README.md`, `TODO.md`, and `components/console/README.md` still describe the retired management plane. Treat them as historical too. Do not use them as the design, the schema, or the deploy model.

If the current trees do not implement a behavior, say that it is not implemented and stop. Do not fill the gap from legacy code, from those docs, or from memory of them. Do not describe that behavior as current, intended, or "meant to" work that way.

A question about current behavior is not a request for the old design. Describe legacy behavior only when the user explicitly asks about the legacy controllers or how the system used to work, and label that answer as historical.

Example. User: "How does VMS handle certificates?"

Bad: explain the old root → backbone CA → application-network CA hierarchy and call it the intended design.

Good: the API server has no certificate routes or schema. The console TLS page calls `GET /api/v1alpha1/certs`, which this server does not implement. Stop there.

## Scope

This file contains repository-wide guidance.

When working in a subdirectory, also consult the nearest `AGENTS.md`, which contains package-specific instructions. Do not consult the guides in the deprecated controller directories unless the user explicitly asks about that legacy code.

## Commands

**Prerequisites:** Node.js, pnpm. Optional for deploy: kubectl, Helm, Helmfile, Podman/Docker.

```bash
pnpm install                          # install all workspace packages
pnpm test:unit                        # run all colocated unit tests
pnpm test:integration:local           # spin up Kind cluster, run integration tests, tear down Kind cluster

# Console build
pnpm --filter vms-console run build
```

Use Kind/integration only when changing deploy, cross-component, or cluster-facing behavior — not for ordinary unit edits.

## Conventions

- **pnpm only** — do not use npm or yarn; workspace packages link via `workspace:*`.
- **Apache 2.0 header** on new `.js` source files (see existing files for the standard block).
- **Respect package boundaries** — shared helpers used by more than one component belong in `modules/`. Do not put HTTP servers, database access, UI, or other component-specific logic there.

## Collaboration

- **Prefer correctness over agreement** — evaluate proposed approaches critically. If a design, implementation, or assumption is flawed or there is a better alternative, explain the tradeoffs and recommend the better approach with supporting reasoning.

## Development guidelines

- **Task-scoped diffs only** — change only what the request requires. Do not refactor, reformat, rename, or “improve” nearby code in the same file unless that change is necessary for the task. Match surrounding code style.
- **Prefer existing patterns** — before introducing a new abstraction, helper, or dependency, look for an existing implementation in the same package and extend or reuse it when appropriate.
- **Manage dependencies with pnpm** — if the requested change requires adding, removing, or updating dependencies, use the appropriate pnpm command rather than editing package.json or pnpm-lock.yaml by hand. If the user has not asked you to install or modify dependencies, ask before running the command.
- **Preserve existing comments** — do not rewrite or delete comments for style or preference. Update a comment only when the code it describes has changed and the comment would otherwise be wrong or misleading (e.g. a function that used to add two values now adds three — update the comment to match). Do not expand, rephrase, or “improve” comments that remain accurate.
- **Comments are for readers, not the agent** — add a comment only when it documents a non-obvious invariant, constraint, or workaround that the code itself does not make clear. Do not narrate what the code does, explain why the agent made a change, or refer to the conversation, the user, or the PR.
    - Good: `// Retry budget is per call; do not reset it inside the loop.`
    - Bad: `// Updated this to use the new helper` / `// Fixed per review feedback`
- **Never hand-edit generated files** — modify the source inputs instead. Generated files (such as pnpm-lock.yaml, dist/, and other build artifacts) may change only as the result of a user-requested command (for example, a build or install). When a generated file changes, state which command produced it.
- **Preserve file history whenever practical** — prefer the smallest change that achieves the goal, and preserve git history whenever possible. When moving or renaming a tracked file, use `git mv` (or an equivalent tracked rename); do not delete-and-recreate.
- **Update unit tests alongside code changes** — when changing source under `modules/` and system components under `components/`, update the colocated `*.test.js`. When adding a new `.js` source file there, add a colocated `<name>.test.js` for exported behavior. Console is outside the Vitest unit project. Do not add or extend tests under the deprecated controllers unless the task explicitly changes that legacy code.
- **Lint/format** — when finished modifying or creating a file, run `pnpm exec eslint --fix`, then `pnpm exec prettier --write`, on the modified files. Do not reformat style outside these commands.

## Testing

Unit tests are colocated alongside their source files. Console is excluded. The Vitest `unit` project still runs tests from the deprecated controllers; do not treat those tests as patterns for new work. Run `pnpm test:unit` before considering a task complete. Do not run Kind/integration unless the change is deploy- or cluster-facing. In these cases, confirm before running integration tests.

## Constraints

- **Never commit secrets:** `.env`, `keycloak.json`, credentials, or tokens (all gitignored).
