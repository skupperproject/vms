# Deployment Manager Design Document

## Purpose

The **Deployment Manager** (`components/deployment-manager`) is a Go service in Skupper VMS that bridges the declarative topology model stored in the VMS `api-server` and target Git repositories used for GitOps delivery.

In the VMS domain model, each Deployment Manager instance is represented by a **Footprint** identified by a unique UUID. One Footprint manages zero or more **DeploymentTargets**, each corresponding to a path in a target Git repository where Skupper site manifests are rendered and maintained.

At a high level, the Deployment Manager is responsible for:

1. Loading its own **Footprint** configuration from `api-server` at startup.
2. Accepting webhook notifications from `api-server` whenever a `DeploymentTarget` requires reconciliation.
3. Fetching the desired topology state (`DeploymentTarget`, `NetworkSite`s, `NetworkAccessPoint`s, and `NetworkLink`s) from `api-server`.
4. Resolving required certificate artifacts for the target topology.
5. Rendering target repository manifests using versioned Go templates.
6. Diffing desired manifests against the current state of the target Git repository and applying changes via the Footprint's configured Git workflow (`commit`, `github-pull-request`, or `gitlab-merge-request`).
7. Reporting reconciliation progress (`currentOrdinal` and lifecycle `status`) back to `api-server`.

---

## Scope

The Deployment Manager component covers the following responsibilities:

- **Runtime configuration & lifecycle**: Environment-variable configuration loading, strict validation, structured logging (`log/slog`), bounded startup retries against `api-server`, and graceful shutdown on `SIGINT`/`SIGTERM`.
- **Webhook & health HTTP server**: Exposing `PUT /api/v1/webhooks/{id}` for reconciliation triggers alongside Kubernetes-compatible `/healthz` and `/readyz` probes.
- **Asynchronous reconciliation engine**: A per-target deduplicating workqueue that decouples HTTP webhook acknowledgment (`202 Accepted`) from repository operations and prevents concurrent reconciliations for the same `DeploymentTarget`.
- **Ordinal & status state machine**: Enforcing single-writer ownership of `currentOrdinal` and `status`, avoiding redundant Git mutations, and handling convergence (`up-to-date`) and terminal errors (`sync-failed`).
- **Typed `api-server` client**: HTTP/JSON client aligned with the OpenAPI schemas under `components/api-server/resources/components/schema/`.
- **Certificate resolution abstraction**: Composable `certs.Resolver` interface wired into the reconciliation pipeline (implemented as a `NoopResolver` placeholder in Phase 1).
- **Versioned template rendering**: Embedded `text/template` renderer keyed by `NetworkSite.Version` (with a `"default"` fallback template set in Phase 1).
- **Deterministic file diffing**: Pure-Go computation of sorted `Added`, `Updated`, and `Deleted` file mutations between current and desired repository states.
- **Pluggable Git workflows**: Factory and `gitworkflow.Workflow` interface supporting `commit`, `github-pull-request`, and `gitlab-merge-request` (implemented as logging stubs in Phase 1).
- **Standalone mock `api-server`**: An in-memory mock server (`cmd/mock-api-server` and `internal/mockapi`) enabling local end-to-end development and testing without PostgreSQL or the full VMS stack.
- **Build & container packaging**: Go module, `Makefile`, colocated unit tests (`go test -race ./...`), and multi-stage `Containerfile` target (`vms-deployment-manager`).

---

## Out of scope

The following responsibilities are explicitly outside the scope of the Deployment Manager:

- **Cluster-side GitOps synchronization**: Pulling manifests from target Git repositories and applying them into Kubernetes clusters or namespaces is performed by an external GitOps tool (such as ArgoCD or Flux).
- **In-cluster operational monitoring**: Observing live Kubernetes cluster/namespace state and reporting the deployed `operOrdinal` back to `api-server` is handled by a separate in-namespace monitor component.
- **Direct mutation of target Kubernetes clusters**: Deployment Manager writes declarative manifests to Git repositories; it does not directly create or patch Skupper workloads in target clusters.
- **VMS control-plane persistence & user CRUD API**: Database schema management, user-facing REST APIs, and the web console belong to `api-server` and `console`.
- **Operating external PKI infrastructure**: Installing, configuring, or administering external certificate management systems (such as `cert-manager` or HashiCorp Vault); Deployment Manager owns certificate bundle resolution and integrates with these systems via a pluggable resolver layer rather than managing their lifecycle.

---

## Design

### Architectural Overview

```mermaid
flowchart LR
    API["VMS api-server"] -- "1. PUT /api/v1/webhooks/{target-id}" --> SRV["HTTP Server\n(internal/server)"]
    SRV -- "2. Enqueue(targetID)" --> REC["Reconciler\n(internal/reconciler)"]
    REC -- "3. GET target & desired state\n9. PUT status & currentOrdinal" --> CLIENT["API Client\n(internal/apiclient)"]
    CLIENT <--> API
    REC -- "4. Resolve()" --> CERTS["Cert Resolver\n(internal/certs)"]
    REC -- "5. Render()" --> TMPL["Template Renderer\n(internal/templates)"]
    REC -- "6. GetCurrentState()\n8. Apply(changeSet)" --> GIT["Git Workflow\n(internal/gitworkflow)"]
    REC -- "7. Compute(current, desired)" --> DIFF["File Diff\n(internal/diff)"]
    GIT <--> REPO["Target Git Repository\n(Git / GitHub / GitLab)"]
    REPO -. "Synced by GitOps\n(Out of Scope)" .-> CLUSTER["Target Cluster / Namespace"]
    CLUSTER -. "Reports operOrdinal\n(Out of Scope)" .-> API
```

#### Package Layout

| Package                  | Responsibility                                                                                                                |
| ------------------------ | ----------------------------------------------------------------------------------------------------------------------------- |
| `cmd/deployment-manager` | Service entrypoint, dependency wiring, startup retry loop, and signal-driven graceful shutdown                                |
| `cmd/mock-api-server`    | Standalone mock `api-server` CLI for local development and manual testing                                                     |
| `internal/config`        | Environment variable parsing, validation, UUID matching, and `slog` logger creation                                           |
| `internal/apiclient`     | OpenAPI-aligned domain models and HTTP/JSON client for `api-server`                                                           |
| `internal/server`        | HTTP server exposing `/api/v1/webhooks/{id}`, `/healthz`, and `/readyz`                                                       |
| `internal/reconciler`    | Per-target deduplicating workqueue and end-to-end reconciliation pipeline                                                     |
| `internal/certs`         | `Resolver` interface, `Bundle` model, and Phase 1 `NoopResolver`                                                              |
| `internal/templates`     | Embedded versioned Go `text/template` loader and renderer (`files/<version>/*.tmpl`)                                          |
| `internal/diff`          | Deterministic file-map diffing (`Added`, `Updated`, `Deleted`)                                                                |
| `internal/gitworkflow`   | `Workflow` interface, Footprint-driven factory, and `commit` / `github-pull-request` / `gitlab-merge-request` implementations |
| `internal/mockapi`       | Thread-safe in-memory mock `api-server` HTTP handler and default/JSON fixtures                                                |

---

### Main workflow (footprint configuration loading and internal flags through environment variables)

#### Environment Variables

The Deployment Manager is configured at startup via POSIX `UPPER_SNAKE_CASE` environment variables validated in `internal/config`:

| Variable                  | Required | Default | Validation / Accepted Values                                            | Description                                                         |
| ------------------------- | -------- | ------- | ----------------------------------------------------------------------- | ------------------------------------------------------------------- |
| `VMS_API_SERVER_ENDPOINT` | Yes      | —       | Valid `http` or `https` URL with non-empty host (trailing `/` stripped) | Base URL of the VMS `api-server` (e.g., `http://api-server:8085`)   |
| `VMS_FOOTPRINT_ID`        | Yes      | —       | Canonical 36-character UUID (`8-4-4-4-12` hex)                          | UUID of the Footprint representing this Deployment Manager instance |
| `VMS_LISTEN_ADDR`         | No       | `:8085` | Non-empty Go `net.Listen` address                                       | HTTP server listen address for webhooks and probes                  |
| `LOG_LEVEL`               | No       | `info`  | `debug`, `info`, `warn` (`warning`), `error` (case-insensitive)         | Minimum structured log level for `log/slog`                         |
| `LOG_FORMAT`              | No       | `text`  | `text` or `json` (case-insensitive)                                     | Output encoding format for `log/slog`                               |

All validation errors are aggregated with `errors.Join` so operators see every missing or malformed variable in a single startup error.

#### Startup, Footprint Loading, and Shutdown Sequence

1. **Load environment configuration**: `config.Load()` parses and validates all environment variables.
2. **Initialize logging**: `config.NewLogger()` configures a default `slog.Logger` writing to `stdout`.
3. **Register signal context**: `signal.NotifyContext` traps `SIGINT` and `SIGTERM`.
4. **Create `api-server` client**: `apiclient.NewHTTPClient` initializes an HTTP client with a `15s` request timeout and a `4 MiB` response body read limit.
5. **Fetch Footprint configuration with bounded retry**:
    - Calls `GET {VMS_API_SERVER_ENDPOINT}/api/v1alpha1/footprints/{VMS_FOOTPRINT_ID}`.
    - Retries up to **5 attempts** with exponential backoff starting at **1s** and capped at **10s** (`1s`, `2s`, `4s`, `8s`) so startup tolerates `api-server` coming up concurrently.
    - **Fast-fail on 404**: If `api-server` returns `404 Not Found` (`apiclient.IsNotFound(err)`), retries stop immediately because a missing Footprint UUID requires operator intervention.
6. **Parse Footprint configuration**:
    - Decodes the `Footprint` payload (`id`, `name`, `apiurl`, `config`).
    - `Footprint.ParseConfig()` extracts known fields (currently `gitWorkflow`) into `FootprintConfig` while preserving the raw JSON in `FootprintConfig.Raw` so future workflow-specific settings can be decoded without altering the startup flow.
7. **Wire pipeline dependencies**:
    - Constructs the Git workflow via `gitworkflow.New(fpConfig, logger)`.
    - Loads embedded Go templates via `templates.NewEmbeddedRenderer(logger)`.
    - Instantiates the certificate resolver (`certs.NewNoopResolver(logger)`).
    - Creates the `reconciler.Reconciler` scoped to `footprint.ID`.
8. **Start worker & HTTP server**:
    - Launches `rec.Run(ctx)` in a background goroutine.
    - Constructs the HTTP handler (`server.New(rec, logger)`), sets readiness to `true`, and starts `http.Server` (`ReadHeaderTimeout: 5s`, `WriteTimeout: 15s`, `IdleTimeout: 60s`).
9. **Graceful shutdown**:
    - Upon `SIGINT`/`SIGTERM` or a fatal HTTP server error, `/readyz` is immediately marked not-ready (`503`), the HTTP server is shut down with a `10s` drain timeout, and `main` waits (`wg.Wait()`) for the reconciler goroutine to finish its current pass and mark the queue closed.

---

### Exposed webhooks API

The HTTP server (`internal/server`) uses Go's standard `net/http.ServeMux` method-and-path routing with no external router dependencies. All responses use `Content-Type: application/json`.

| Method & Path               | Purpose                                         | Status Codes & Behavior                                                                                                                                                                                                   |
| --------------------------- | ----------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `PUT /api/v1/webhooks/{id}` | Trigger reconciliation for a `DeploymentTarget` | `202 Accepted` when enqueued; `400 Bad Request` for invalid UUID; `405 Method Not Allowed` for non-`PUT` methods; `503 Service Unavailable` when shutting down; `500 Internal Server Error` on unexpected enqueue failure |
| `GET /healthz`              | Liveness probe                                  | `200 OK` with `{"status":"ok"}` whenever the process is serving HTTP                                                                                                                                                      |
| `GET /readyz`               | Readiness probe                                 | `200 OK` with `{"status":"ready"}` once Footprint config is loaded and worker is active; `503 Service Unavailable` with `{"status":"not-ready"}` before startup completes or during shutdown                              |

#### Webhook Contract (`PUT /api/v1/webhooks/{id}`)

- **Caller**: `api-server` (or `mock-api-server` during local testing) computes the webhook URL from the Footprint's `apiurl` field: `{footprint.apiurl}/api/v1/webhooks/{deployment-target-id}`.
- **Path parameter `{id}`**: Must be a canonical 36-character UUID identifying the `DeploymentTarget`.
- **Request body**: None required; the Deployment Manager always fetches the authoritative state from `api-server` during reconciliation rather than trusting push payloads.
- **Asynchronous acknowledgment**: Enqueuing is non-blocking. On success, the endpoint immediately returns:

```json
{
    "status": "accepted",
    "deploymentTargetId": "22222222-2222-2222-2222-222222222222"
}
```

---

### The reconciliation flow

#### Deduplicating Workqueue & Concurrency Model

Webhook requests are decoupled from reconciliation execution through an in-memory per-target coalescing workqueue inside `reconciler.Reconciler`:

- State is guarded by a `sync.Mutex` tracking a FIFO `queue` slice alongside three maps keyed by `targetID`: `queued`, `active`, and `dirty`, plus a buffered signaling channel (`notify`, capacity `1`).
- **Coalescing while queued**: If a webhook arrives for a `targetID` already in `queued`, it is dropped as a duplicate because the upcoming pass will fetch the latest state from `api-server`.
- **Dirty marking while active**: If a webhook arrives while `targetID` is currently reconciling (`active[targetID] == true`), `dirty[targetID]` is set to `true`. When the in-flight pass completes, `finishActive` re-enqueues `targetID` (unless shutting down). This guarantees at most one concurrent reconciliation per target while ensuring no update is lost.
- **Shutdown safety**: When the worker exits on context cancellation, `closed` is set to `true`, causing subsequent `Enqueue` calls to return `ErrShuttingDown` (mapped to HTTP `503`).

#### Ordinals & DeploymentTarget Status Lifecycle

Rollout progress is coordinated through three monotonically increasing ordinals with strict **single-writer ownership**:

| Field            | JSON Key         | Owner                 | Semantics                                                                                                                                                                                                                          |
| ---------------- | ---------------- | --------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `AdminOrdinal`   | `adminordinal`   | `api-server` (`push`) | Desired configuration ordinal. Incremented on each push (which clears `pendingchanges`).                                                                                                                                           |
| `CurrentOrdinal` | `currentordinal` | `deployment-manager`  | Ordinal currently being reconciled or last attempted by Deployment Manager. Set to `adminOrdinal` when entering `updating-repo`, serializing rollouts per target until `operOrdinal` catches up or a failed ordinal is superseded. |
| `OperOrdinal`    | `operordinal`    | In-namespace monitor  | Latest ordinal actually deployed in the target Kubernetes cluster/namespace after GitOps sync.                                                                                                                                     |

Lifecycle statuses owned by the Deployment Manager:

| Status             | Terminal | Meaning                                                                                                                                                       |
| ------------------ | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `never-configured` | No       | Initial state before any configuration has been pushed or reconciled.                                                                                         |
| `updating-repo`    | No       | Reconciliation is actively running for `currentOrdinal` (set to `adminOrdinal` on entry).                                                                     |
| `awaiting-review`  | No       | Manifests for `currentOrdinal` were submitted via a review-gated workflow (GitHub PR / GitLab MR) and await merge; tracked periodically by the DM.            |
| `syncing-repo`     | No       | Manifests for `currentOrdinal` are in the target branch; awaiting external GitOps sync to advance `operOrdinal`.                                              |
| `up-to-date`       | Yes      | Cluster has converged (`operOrdinal == adminOrdinal`). No further work until the next push.                                                                   |
| `sync-failed`      | Yes      | Terminal failure for `currentOrdinal` (reconciliation error or rejected/closed PR/MR). No further automated retries until a new push advances `adminOrdinal`. |

#### Step-by-Step Reconciliation Pipeline

```mermaid
flowchart TD
    subgraph RECON_GATE["Webhook / Reconciliation Flow"]
        START(["Target dequeued (dt)"]) --> CHECK_ZERO{"adminOrdinal == 0?"}
        CHECK_ZERO -- Yes --> SKIP_ZERO(["Skip (not pushed yet)"])
        CHECK_ZERO -- No --> CHECK_OPER{"operOrdinal == adminOrdinal?"}

        CHECK_OPER -- Yes --> CHECK_UP{"dt.status == 'up-to-date'?"}
        CHECK_UP -- Yes --> SKIP_UP(["Skip (already up-to-date)"])
        CHECK_UP -- No --> MARK_UP["Update dt.status = 'up-to-date'"] --> DONE_UP(["Done"])

        CHECK_OPER -- No --> CHECK_ANOMALY{"adminOrdinal < operOrdinal?"}
        CHECK_ANOMALY -- Yes --> LOG_ANOMALY(["Log unexpected condition & skip"])

        CHECK_ANOMALY -- "No (adminOrdinal > operOrdinal)" --> CHECK_READY{"(dt.status in ['up-to-date', 'sync-failed', 'never-configured']\nOR currentOrdinal == operOrdinal)\nAND currentOrdinal < adminOrdinal?"}
        CHECK_READY -- Yes --> BEGIN_RECON
        CHECK_READY -- No --> CHECK_RECOVER{"dt.status == 'updating-repo'\nAND currentOrdinal > operOrdinal?"}
        CHECK_RECOVER -- "Yes (DM recovery)" --> BEGIN_RECON
        CHECK_RECOVER -- No --> NOOP(["Nothing to do (skip)"])

        subgraph PIPELINE["Reconciliation Pipeline"]
            BEGIN_RECON["Set dt.currentOrdinal = adminOrdinal\nSet dt.status = 'updating-repo'"] --> FETCH["Retrieve desired state\nfor adminOrdinal"]
            FETCH --> RENDER["Render templates"]
            RENDER --> PUSH_GIT["Execute Git workflow"]
            PUSH_GIT --> GIT_OK{"Succeeded?"}
            GIT_OK -- "Yes (direct commit)" --> SET_SYNC["Set dt.status = 'syncing-repo'"] --> PIPE_DONE(["Done"])
            GIT_OK -- "Yes (review workflow)" --> SET_REVIEW["Set dt.status = 'awaiting-review'"] --> PIPE_DONE
            GIT_OK -- No --> SET_FAILED["Set dt.status = 'sync-failed'"] --> PIPE_DONE

            FETCH -. error .-> SET_FAILED
            RENDER -. error .-> SET_FAILED
        end
    end

    subgraph REVIEW_TRACKER["Periodic Tracker (Targets in 'awaiting-review')"]
        POLL(["Periodic tick:\nInspect PR/MR for currentOrdinal"]) --> PR_STATE{"PR/MR state?"}
        PR_STATE -- "Open" --> KEEP_WAIT(["Keep 'awaiting-review'"])
        PR_STATE -- "Merged" --> PR_MERGED["Set dt.status = 'syncing-repo'\n(for currentOrdinal)"] --> WAIT_GITOPS(["Done (wait for operOrdinal)"])
        PR_STATE -- "Rejected / Closed" --> PR_REJECTED["Set dt.status = 'sync-failed'\n(for currentOrdinal)"] --> CHECK_QUEUED{"adminOrdinal > currentOrdinal?"}
        CHECK_QUEUED -- Yes --> ENQUEUE["Enqueue target (dedup)"]
        CHECK_QUEUED -- No --> TRACKER_DONE(["Done"])
    end

    ENQUEUE -. triggers .-> START
```

Detailed stage behavior:

1. **Fetch & validate `DeploymentTarget`**: Calls `GET /api/v1alpha1/deploymenttargets/{id}` and verifies `target.Footprint == r.footprintID`. Targets belonging to a different Footprint are rejected with an error.
2. **Ordinal & status gating**:
    - `adminOrdinal == 0`: Skipped (nothing pushed yet; avoids marking an unconfigured target `up-to-date`).
    - `operOrdinal == adminOrdinal`: If `status == "up-to-date"`, skipped; otherwise updates `status = "up-to-date"` without touching Git.
    - `adminOrdinal < operOrdinal`: Logs an unexpected condition and skips reconciliation.
    - Otherwise (`adminOrdinal > operOrdinal`), starts reconciliation if either of the following holds:
        - **Ready for next rollout**: `(status in ("up-to-date", "sync-failed", "never-configured") OR currentOrdinal == operOrdinal) AND currentOrdinal < adminOrdinal`. This handles the initial push (`never-configured`), subsequent pushes after convergence (`up-to-date`), retries after a new push supersedes a failed ordinal (`sync-failed`), and queued pushes once an earlier `syncing-repo` rollout finishes syncing (`currentOrdinal == operOrdinal`).
        - **DM crash recovery**: `status == "updating-repo" AND currentOrdinal > operOrdinal`. Resumes reconciliation if the Deployment Manager restarted after entering `updating-repo`.
    - Otherwise (for example, an in-flight rollout is still in `syncing-repo` or `awaiting-review` with `currentOrdinal > operOrdinal`, or a duplicate webhook arrives for a `sync-failed` ordinal where `currentOrdinal == adminOrdinal`), nothing is done.
3. **Enter `updating-repo`**: Updates `currentOrdinal = target.AdminOrdinal` and `status = "updating-repo"` up front. Advancing `currentOrdinal` immediately records the active rollout ordinal (preventing overlapping rollouts), while the `updating-repo` recovery rule ensures a mid-run crash can still be resumed on restart.
4. **Fetch desired state (`APIClient.FetchDesiredState`)**:
    - Retrieves `NetworkSite`s referencing `target.ID` (`0..N` sites). If none exist, returns an empty site list so any stale manifests in Git can be deleted.
    - Retrieves `NetworkAccessPoint`s belonging to each site, outgoing `NetworkLink`s where `connectingsite == site.ID`, and resolves each link's remote `NetworkAccessPoint` (`hostname`, `port`) for template rendering.
    - _Phase 1 adapter note_: Currently queries the existing unfiltered list routes (`/networksites`, `/networkaccesspoints`, `/networklinks`) and filters client-side for compatibility with the current `api-server`.
5. **Resolve certificates**: Invokes `certResolver.Resolve(ctx, desiredState)` to obtain a `certs.Bundle`.
6. **Render templates (`templates.VersionedRenderer`)**:
    - Selects the embedded template set under `internal/templates/files/<version>/*.tmpl` based on `NetworkSite.Version` (defaulting to `"default"` when empty).
    - Executes templates with `Option("missingkey=error")` and context `{Version, Target, Site, AccessPoints, Links, RemoteAccessPoints, Certs}`.
    - Produces a `map[string][]byte` keyed by `<siteName-or-ID>/<outputFileName>` (e.g., `west/site.yaml`).
7. **Read current Git state**: Invokes `workflow.GetCurrentState(ctx, target)` to obtain the current file map for `target.RepositoryPath`.
8. **Compute deterministic diff (`diff.Compute`)**:
    - Compares `currentFiles` and `desiredFiles` byte-for-byte, producing a `diff.ChangeSet` with lexicographically sorted `Added`, `Updated`, and `Deleted` slices.
    - If `changes.IsEmpty()`, skips `workflow.Apply` and updates `status = "syncing-repo"` (with `currentOrdinal` already set to `adminOrdinal`).
9. **Apply Git workflow**: Invokes `workflow.Apply(ctx, target, changes)`, which returns a `gitworkflow.Result{NextStatus, Reference}`.
10. **Report final status**: Calls `PUT /api/v1alpha1/deploymenttargets/{id}` with `currentOrdinal = target.AdminOrdinal` and `status = nextStatus` (`syncing-repo` for direct commits, `awaiting-review` for PR/MR workflows; defaulting to `syncing-repo` if `NextStatus` is empty).
11. **Error handling (`reportSyncFailed`)**:
    - If steps 4–9 fail and the failure was **not** caused by context cancellation/shutdown (`ctx.Err() == nil`), the reconciler updates `status = "sync-failed"` (keeping `currentOrdinal = target.AdminOrdinal`).
    - Because `currentOrdinal == adminOrdinal`, duplicate webhooks for the failed ordinal are skipped, while a subsequent `push` increments `adminOrdinal` (`currentOrdinal < adminOrdinal`) and naturally restarts reconciliation without `api-server` needing to reset `status`.

#### Periodic Tracking of `awaiting-review` Targets

Because review-gated workflows (`github-pull-request` and `gitlab-merge-request`) pause rollouts in `awaiting-review`, the Deployment Manager periodically inspects targets in `awaiting-review` to track the Pull Request / Merge Request associated with `currentOrdinal`:

- **Open**: Keeps `status = "awaiting-review"` and waits for the next check.
- **Merged**: Updates `status = "syncing-repo"` for `currentOrdinal`, allowing external GitOps synchronization to apply the merged changes and advance `operOrdinal`.
- **Rejected / Closed without merge**: Updates `status = "sync-failed"` for `currentOrdinal`. If `adminOrdinal > currentOrdinal` (a newer push was already requested while the PR/MR was under review), the tracker immediately enqueues the target into the deduplicating workqueue so reconciliation of the newer `adminOrdinal` begins without waiting for another push.

---

### Certificate Management

Certificate handling is isolated behind `internal/certs` so PKI integration can evolve independently of the reconciler and template engine:

- **Interface & data model (`internal/certs/resolver.go`)**:
    - `certs.Bundle` carries resolved certificate material (`Certificates map[string][]byte`).
    - `certs.Resolver` defines `Resolve(ctx context.Context, state apiclient.DesiredState) (Bundle, error)`.
- **Pipeline integration**:
    - The reconciler invokes `certResolver.Resolve(ctx, desiredState)` immediately after fetching desired state and passes the returned `certs.Bundle` directly into `renderer.Render(ctx, desiredState, certBundle)` (exposed to templates as `.Certs`).
    - Any error returned by the resolver aborts reconciliation and triggers `reportSyncFailed`.
- **Current Phase 1 state**:
    - `NoopResolver` logs the target ID and site count at `debug` level and returns an empty `Bundle`.
- **Target integration model**:
    - Issuing and resolving certificate bundles for `DeploymentTarget` topologies is the responsibility of the Deployment Manager, implemented through a **pluggable Certificate Management model** behind `certs.Resolver` (selected and configured per Footprint).
    - Planned initial pluggable providers include:
        - **Self-signed (internal)**: A built-in certificate issuer for standalone or lightweight deployments without external PKI dependencies.
        - **`cert-manager`**: Integration with Kubernetes `cert-manager` for automated certificate provisioning.
        - **HashiCorp Vault**: Integration with Vault's PKI secrets engine.
    - Each `certs.Resolver` provider will produce the certificate artifacts or references required for each `NetworkSite`, `NetworkAccessPoint`, and `NetworkLink` while respecting GitOps security boundaries (e.g., emitting `cert-manager` `Certificate` manifests, external/sealed secret references, or Skupper access grants/tokens as appropriate for the Footprint and provider).

---

### Git workflows

Repository I/O is abstracted behind `internal/gitworkflow` so each Footprint can choose its change-delivery model without changing the reconciliation pipeline.

#### Interface & Factory

```go
type Workflow interface {
    Name() string
    GetCurrentState(ctx context.Context, target apiclient.DeploymentTarget) (map[string][]byte, error)
    Apply(ctx context.Context, target apiclient.DeploymentTarget, changes diff.ChangeSet) (Result, error)
}
```

At startup, `gitworkflow.New(fpConfig, logger)` selects the workflow implementation based on `Footprint.Config.gitWorkflow`:

| `gitWorkflow` Value               | Implementation               | Resulting `NextStatus` | Intended Behavior                                                                                |
| --------------------------------- | ---------------------------- | ---------------------- | ------------------------------------------------------------------------------------------------ |
| `commit` _(default when omitted)_ | `CommitWorkflow`             | `syncing-repo`         | Commits and pushes manifest changes directly to the target branch under `target.RepositoryPath`. |
| `github-pull-request`             | `GitHubPullRequestWorkflow`  | `awaiting-review`      | Pushes changes to a feature/sync branch and opens or updates a GitHub Pull Request for review.   |
| `gitlab-merge-request`            | `GitLabMergeRequestWorkflow` | `awaiting-review`      | Pushes changes to a feature/sync branch and opens or updates a GitLab Merge Request for review.  |

- Any unrecognized `gitWorkflow` value fails fast at startup.
- Workflow-specific configuration (repository URL, base branch, credentials reference, reviewer/label metadata) is preserved in `FootprintConfig.Raw` (`json.RawMessage`) for decoding by concrete implementations.
- **Current Phase 1 state**: All three workflows are implemented as stubs: `GetCurrentState` returns an empty file map, and `Apply` logs the summary (`added`, `updated`, `deleted` counts at `info` level; individual file paths and byte sizes at `debug` level) and returns the corresponding `NextStatus`.
- **Container runtime note**: The current `vms-deployment-manager` image uses `FROM scratch` with `/etc/ssl/certs/ca-certificates.crt` copied in, which fits pure-Go Git clients (e.g., `go-git`) and HTTPS API clients for GitHub/GitLab. If a future workflow shells out to the `git` binary, the final stage in `Containerfile` will switch to `ubi-minimal` with `git-core`.

---

## Usage

### Building

**Prerequisites**: Go `1.26+` (and Docker or Podman for container image builds).

All local Go commands are run from `components/deployment-manager/`:

```bash
cd components/deployment-manager

# Build Deployment Manager binary -> bin/deployment-manager
make build

# Build standalone mock api-server binary -> bin/mock-api-server
make build-mock-api

# Run all unit tests with race detector
make test
# or directly:
go test -race ./...

# Run static analysis and formatting
make vet
make fmt
```

To build the minimal container image (`vms-deployment-manager` target in the root `Containerfile`):

```bash
# From the repository root
docker build -f Containerfile --target vms-deployment-manager .

# Or from components/deployment-manager/ (defaults to quay.io/skupper/vms-deployment-manager:latest)
make image
# Override engine or image tag if needed:
make image CONTAINER_ENGINE=podman IMAGE_NAME=localhost/vms-deployment-manager:dev
```

---

### Testing with the mock server

The standalone **mock `api-server`** (`cmd/mock-api-server` + `internal/mockapi`) provides a thread-safe, in-memory implementation of the VMS `api-server` routes needed by the Deployment Manager, removing the need for PostgreSQL or the full VMS stack during local development.

#### Built-in Seeded Topology

When started without `-data`, the mock server seeds a default topology using deterministic UUIDs:

- **Footprint**: `11111111-1111-1111-1111-111111111111` (`mock-footprint`, `gitWorkflow: "commit"`)
- **DeploymentTarget**: `22222222-2222-2222-2222-222222222222` (`mock-target`, path `deployments/mock-target`, initial `adminordinal: 1`, `operordinal: 0`, `currentordinal: 0`, `status: "never-configured"`)
- **NetworkSites**: `west` (`33333333-3333-3333-3333-333333333331`) and `east` (`33333333-3333-3333-3333-333333333332`), both `version: "default"`
- **NetworkAccessPoint**: `west-inter-router` (`west.example.local:55671`, `kind: "inter-router"`) on `west`
- **NetworkLink**: `east` → `west-inter-router` (`cost: 1`)

#### Mock Server Flags & Environment Variables

| CLI Flag        | Environment Variable   | Default                 | Description                                                                                                                                   |
| --------------- | ---------------------- | ----------------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| `-addr`         | `MOCK_API_LISTEN_ADDR` | `:8086`                 | HTTP listen address for mock `api-server`                                                                                                     |
| `-webhook-url`  | `MOCK_DM_WEBHOOK_URL`  | `http://127.0.0.1:8085` | Base URL of Deployment Manager used to fire webhooks on `/push` and `operordinal` updates                                                     |
| `-git-workflow` | `MOCK_GIT_WORKFLOW`    | `commit`                | Git workflow for the built-in seeded Footprint (`commit`, `github-pull-request`, or `gitlab-merge-request`); ignored when `-data` is provided |
| `-data`         | —                      | _(built-in)_            | Optional path to a JSON fixture file defining `footprints`, `deploymenttargets`, `networksites`, `networkaccesspoints`, and `networklinks`    |
| `-log-level`    | `LOG_LEVEL`            | `info`                  | Log level (`debug`, `info`, `warn`, `error`)                                                                                                  |

#### End-to-End Local Walkthrough

**Terminal 1 — Start the mock `api-server`:**

```bash
cd components/deployment-manager
make run-mock-api
```

**Terminal 2 — Start the Deployment Manager:**

```bash
cd components/deployment-manager
VMS_API_SERVER_ENDPOINT=http://127.0.0.1:8086 \
VMS_FOOTPRINT_ID=11111111-1111-1111-1111-111111111111 \
LOG_LEVEL=debug \
go run ./cmd/deployment-manager
```

**Terminal 3 — Exercise probes, serialized rollouts, and convergence:**

```bash
# 1. Verify Deployment Manager health and readiness
curl -s http://127.0.0.1:8085/healthz
curl -s http://127.0.0.1:8085/readyz

# 2. Trigger a push (increments adminordinal to 2 and fires PUT /api/v1/webhooks/{id})
curl -s -X PUT http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222/push

# 3. Inspect updated DeploymentTarget state (status: "syncing-repo", currentordinal: 2, adminordinal: 2, operordinal: 0)
curl -s http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222

# 4. Trigger a second push while ordinal 2 is still syncing (adminordinal becomes 3)
#    DM skips reconciliation because currentordinal (2) > operordinal (0)
curl -s -X PUT http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222/push
curl -s http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222

# 5. Simulate the in-namespace monitor reporting operordinal=2
#    mock-api-server automatically fires the DM webhook; DM sees currentordinal == operordinal < adminordinal
#    and reconciles ordinal 3 (currentordinal: 3, status: "syncing-repo")
curl -s -X PUT http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222 \
  -H "Content-Type: application/json" \
  -d '{"operordinal": 2}'
curl -s http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222

# 6. Simulate the monitor reporting operordinal=3 -> DM automatically marks status "up-to-date"
curl -s -X PUT http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222 \
  -H "Content-Type: application/json" \
  -d '{"operordinal": 3}'
curl -s http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222
```

To test review-gated workflows (`github-pull-request` or `gitlab-merge-request`) with the built-in topology, pass `-git-workflow` (or `MOCK_GIT_WORKFLOW`):

```bash
go run ./cmd/mock-api-server -git-workflow github-pull-request -log-level debug
```

Because the Phase 1 PR/MR workflows are stubs whose periodic `CheckReviewStatus` returns `open`, you can simulate a PR merge or rejection via `PUT /api/v1alpha1/deploymenttargets/{id}` (`{"status": "syncing-repo"}` or `{"status": "sync-failed"}`), or simulate DM crash recovery by setting `{"status": "updating-repo"}` and firing `PUT /api/v1/webhooks/{id}`.

For custom topologies, pass a JSON fixture file via `-data`:

```bash
go run ./cmd/mock-api-server -data /path/to/fixture.json -log-level debug
```

---

## Next steps

The following work items remain to transition Deployment Manager from Phase 1 into full production operation:

1. **Implement Git Workflows (`internal/gitworkflow`)**
    - Define the Footprint `config` schema for Git repositories (repository URL, base branch, commit author, PR/MR title/body templates, reviewer/label configuration, and credential references).
    - Implement concrete `GetCurrentState` and `Apply` logic for `commit`, `github-pull-request`, and `gitlab-merge-request` (evaluating pure-Go `go-git` + GitHub/GitLab APIs versus shelling out to `git` with a `ubi-minimal` container base).
    - Add secure repository authentication (Kubernetes Secrets, SSH keys, Personal Access Tokens, or GitHub Apps).
    - Implement periodic tracking of `awaiting-review` targets to detect PR/MR merges (`awaiting-review` → `syncing-repo`) and rejections/closures (`awaiting-review` → `sync-failed`, enqueuing the target via the deduplicating queue when `adminOrdinal > currentOrdinal`).

2. **Implement Pluggable Certificate Management (`internal/certs`)**
    - Define the Footprint `config` schema and factory for selecting and configuring a `certs.Resolver` provider per Footprint.
    - Implement the initial pluggable `certs.Resolver` providers for issuing certificate bundles: an internal self-signed provider, `cert-manager`, and HashiCorp Vault.
    - Finalize the GitOps-safe delivery mechanism for certificate artifacts across providers (e.g., rendering `cert-manager` `Certificate` CRs, ExternalSecrets/SealedSecrets, or Skupper access grants/tokens rather than committing raw private keys to Git).
    - Support certificate rotation workflows so expiring or rotated certificates trigger re-reconciliation of affected `DeploymentTarget`s.

3. **Align Communication Between Deployment Manager and `api-server`**
    - **Status updates**: Add `PUT` (or `PATCH`) `/api/v1alpha1/deploymenttargets/{id}` (or a dedicated status endpoint) in `components/api-server` so Deployment Manager can persist `currentordinal` and `status` while preserving single-writer separation from the deployment monitor's `operordinal` updates.
    - **Push & webhook dispatch**: Implement `PUT /api/v1alpha1/deploymenttargets/{id}/push` in `components/api-server` (currently stubbed) to atomically increment `adminordinal`, clear `pendingchanges`, and invoke `PUT {footprint.apiurl}/api/v1/webhooks/{id}`. Also fire webhooks when `operordinal` is updated so Deployment Manager can transition converged targets to `up-to-date`.
    - **Server-side filtered queries**: Add filtered read endpoints in `api-server` (e.g., `GET /api/v1alpha1/networksites?deploymenttarget={id}`, `GET /api/v1alpha1/networksites/{id}/networkaccesspoints`, `GET /api/v1alpha1/networksites/{id}/networklinks`, or a consolidated desired-state endpoint) and update `internal/apiclient/client.go` to remove client-side filtering of full table lists.
    - **Site version field**: Add a `version` column and OpenAPI schema property to `NetworkSite` in `api-server` to drive deterministic template version selection.
    - **Mutual authentication & security**: Secure both `deployment-manager` → `api-server` requests and `api-server` → `deployment-manager` webhook callbacks (e.g., mTLS, bearer tokens, or HMAC webhook signatures).

4. **Author Production Versioned Manifest Templates (`internal/templates`)**
    - Replace the Phase 1 placeholder `files/default/site.yaml.tmpl` with full Skupper CRD manifest templates per supported site version (`Site`, `Listener`, `Connector`, `Link`, `AccessToken`/`AccessGrant`, etc.).
    - Pin any introduced Kubernetes or Skupper Go module dependencies (`k8s.io/client-go`, `github.com/skupperproject/skupper`) to match `skupperproject/skupper`'s `go.mod`.

5. **Resilience, Observability & Deployment Packaging**
    - Add a startup / periodic resync sweep across all `DeploymentTarget`s belonging to the Footprint so missed webhooks during downtime are automatically recovered.
    - Distinguish transient errors (network/rate-limit retries with bounded backoff) from terminal errors before recording `sync-failed`.
    - Expose Prometheus metrics (reconciliation latency, queue depth, outcome counts) alongside `slog` logs.
    - Add Helm/Helmfile deployment manifests, RBAC definitions, and CI workflow checks (`go test -race`, `go vet`, and `vms-deployment-manager` container image build).
