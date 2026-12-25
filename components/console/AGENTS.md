# Console — Agent Guide

React UI for SkupperVMS.

Workspace package name is **`vms-console`**; directory is `components/console`.

## Scope

Edit this package for UI pages, Carbon components, routing, and client-side API calls. Backend logic, auth, and APIs do not belong in this package.

## Commands

```bash
# From repo root
pnpm --filter vms-console run build   # Vite → components/console/dist/
```

**Do not** use isolated `pnpm --filter vms-console run dev` for API-integrated work — that Vite server has no backend, so the UI appears broken.

## Conventions

- **Stack:** React 19, React Router 7, Vite 8, IBM Carbon (`@carbon/react`), Sass.
- **New pages:** add under `src/pages/`, register route in `src/App.jsx`, add nav link in `src/components/Navigation/Navigation.jsx`.
- Follow Carbon patterns; keep UI thin — call APIs (`/api/v1alpha1/`), no business logic in the console.
- Build output is `dist/` (Vite `outDir`).

## Testing

`App.test.jsx` exists but is **not** in the Vitest `unit` project.

## Constraints

- No backend or domain orchestration in the UI.
