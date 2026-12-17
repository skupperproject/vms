# Deployment Manager — Agent Guide

Go service (represented in VMS as a **Footprint**) that bridges the VMS `api-server` and target Git repositories.

## Scope

Edit this package for Deployment Manager logic, Go templates, Git workflows, `api-server` REST client code, and the standalone mock `api-server`. This directory is a Go module excluded from `pnpm-workspace.yaml`; do not add Node.js/pnpm code here.

## Commands

Run from `components/deployment-manager/`:

```bash
go test -race ./...          # run all unit tests with race detector
go vet ./...                 # static analysis
make build                   # build bin/deployment-manager
make build-mock-api          # build bin/mock-api-server
make run-mock-api            # start local mock api-server on :8086
make fmt                     # format Go sources with gofmt -s
```

Run from the repository root to build the container image:

```bash
docker build -f Containerfile --target vms-deployment-manager .
```

### Local end-to-end run with mock `api-server`

```bash
# Terminal 1 (from components/deployment-manager/)
make run-mock-api

# Terminal 2 (from components/deployment-manager/)
VMS_API_SERVER_ENDPOINT=http://127.0.0.1:8086 \
VMS_FOOTPRINT_ID=11111111-1111-1111-1111-111111111111 \
LOG_LEVEL=debug \
go run ./cmd/deployment-manager

# Terminal 3 — trigger a push (increments adminordinal and fires the DM webhook)
curl -X PUT http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222/push
```

## Architectural ownership

| Responsibility                                                               | Source of truth                  |
| ---------------------------------------------------------------------------- | -------------------------------- |
| Service entrypoint, startup retry, shutdown                                  | `cmd/deployment-manager/main.go` |
| Standalone mock `api-server` CLI                                             | `cmd/mock-api-server/main.go`    |
| Env config, UUID validation, `slog` setup                                    | `internal/config/`               |
| `api-server` REST client & OpenAPI models                                    | `internal/apiclient/`            |
| In-memory mock `api-server` handler                                          | `internal/mockapi/`              |
| Certificate resolution (placeholder)                                         | `internal/certs/`                |
| Versioned Go template renderer & templates                                   | `internal/templates/`            |
| Deterministic file diffing                                                   | `internal/diff/`                 |
| Git workflow factory & implementations                                       | `internal/gitworkflow/`          |
| Deduplicating workqueue & reconciliation pipeline                            | `internal/reconciler/`           |
| Webhook & probe HTTP server (`/api/v1/webhooks/{id}`, `/healthz`, `/readyz`) | `internal/server/`               |

## Conventions

- **Apache 2.0 header** on every new `.go` file.
- **Structured logging with `log/slog`**:
    - Use `Info` for lifecycle events and reconciliation milestones.
    - Use `Debug` for detailed payloads, file paths, and per-step traces.
    - Always pass attributes as explicit key-value pairs (e.g., `logger.Info("...", "target_id", id)`).
    - Wrap returned errors with context (`fmt.Errorf("...: %w", err)`).
- **Dependency alignment with Skupper**: Keep `go.mod` minimal. Whenever Kubernetes or Skupper libraries (`k8s.io/client-go`, `k8s.io/api`, `k8s.io/apimachinery`, `github.com/skupperproject/skupper`) are added, align their versions with `https://github.com/skupperproject/skupper`'s `go.mod` (especially `k8s.io/client-go`).
- **Containerfile**: Built via the root `Containerfile` (`vms-deployment-manager` target), following `skupperproject/skupper`'s `Dockerfile.controller` (`CGO_ENABLED=0`, BuildKit cache mounts, minimal runtime, non-root `USER 10000`). Keep `/etc/ssl/certs/ca-certificates.crt` copied into `scratch` for outbound HTTPS; if future Git workflows require shelling out to the `git` CLI instead of pure-Go Git, switch the runtime base to `ubi-minimal` with `git-core`.
- **Testing**: Place colocated `*_test.go` files beside implementation packages; use `net/http/httptest` and `internal/mockapi` for HTTP and pipeline tests. Always run `go test -race ./...` and `go vet ./...` before completing a task.
