# `@vms/modules` — Agent Guide

Shared library for SkupperVMS: AMQP, kube helpers, protocol messages, state-sync, logging, and utilities. Any component can use these modules.

## Scope

Edit this package when adding or changing helpers shared across components. Do not put Express routes, Postgres access, OIDC, UI logic, or component-specific orchestration here.

## Key modules

Library only — no standalone process.

**Prefer subpath imports**. The root namespace import (@vms/modules) remains available for compatibility.

| Import                    | Module                                                 |
| ------------------------- | ------------------------------------------------------ |
| `@vms/modules/amqp`       | AMQP connection/sender helpers                         |
| `@vms/modules/common`     | Shared constants (addresses, annotations, state types) |
| `@vms/modules/kube`       | Kubernetes object load/apply helpers                   |
| `@vms/modules/log`        | Logging                                                |
| `@vms/modules/protocol`   | Claim/protocol message builders                        |
| `@vms/modules/router`     | Router management helpers                              |
| `@vms/modules/state-sync` | Peer state sync (works over AMQP)                      |
| `@vms/modules/util`       | Small utilities                                        |

## Conventions

- **Side-effect-free on import** — modules initialize only when `Start()` (or equivalent) is called with injected deps.
- **No Express, `pg`, or component deps** — keep this package free of component packages.
- **Constants live in `common.js`** — AMQP addresses, K8s annotation keys (`vms/state-*`, `vms/tls-inject`, …), state types, object names. Prefer reusing these constants rather than introducing new annotation keys or object names.
- Prefer named exports; components typically use subpath imports.

## Testing

Colocated unit tests: `src/*.test.js`. Prefer pure unit tests; mock I/O at module boundaries when needed. Run `pnpm test:unit` from the repo root.

## Constraints

- Do **not** add component-specific logic here. Keep that in the component that owns it.
- Keep this package free of HTTP/API and DB concerns. `state-sync` is designed to run over AMQP, not tied to HTTP.
- Do not introduce secrets or env-specific config; callers pass configuration in.
- **Preserve backwards compatibility** — changes to exported modules affect every component that imports them. Avoid breaking public APIs unless the change is explicitly requested.
