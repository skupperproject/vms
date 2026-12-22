# Deployment Manager — Design Overview

## Purpose

The **Deployment Manager** bridges the declarative topology stored in the VMS `api-server` and the target Git repositories used for GitOps delivery.

In VMS, each Deployment Manager instance is represented by a **Footprint** (identified by a unique UUID). A Footprint manages zero or more **DeploymentTargets**, each mapping to a path in a target Git repository where Skupper manifests are rendered and maintained.

At a high level, the Deployment Manager:

1. Loads its **Footprint** configuration from `api-server` at startup.
2. Receives webhook notifications from `api-server` when a `DeploymentTarget` needs reconciliation.
3. Fetches the desired topology (`DeploymentTarget`, `NetworkSite`s, `NetworkAccessPoint`s, and `NetworkLink`s) from `api-server`.
4. Resolves/issues required certificate bundles for the topology.
5. Renders target repository manifests using versioned templates.
6. Diffs rendered manifests against the target Git repository and applies changes through the Footprint's configured Git workflow (`commit`, `github-pull-request`, or `gitlab-merge-request`).
7. Reports rollout progress (`currentOrdinal` and `status`) back to `api-server`.

## Scope

- **Startup & configuration**: Environment-variable configuration, Footprint retrieval from `api-server` with startup retry/backoff, structured logging, and graceful shutdown.
- **Webhook & probe API**: Exposing `PUT /api/v1/webhooks/{id}` alongside `/healthz` and `/readyz` probes.
- **Asynchronous reconciliation**: Per-target deduplicating queue that acknowledges webhooks immediately and prevents concurrent mutations on the same target.
- **Ordinal & status lifecycle**: Maintaining single-writer ownership of `currentOrdinal` and `status`, handling convergence (`up-to-date`), and recording failures (`sync-failed`).
- **Pluggable certificate management**: Resolving/issuing certificate bundles for rendered topologies (no-op placeholder in Phase 1).
- **Versioned manifest rendering & diffing**: Generating deterministic file diffs (`Added`, `Updated`, `Deleted`) from version-selected templates (placeholder template in Phase 1).
- **Pluggable Git workflows**: Supporting direct commits, GitHub Pull Requests, and GitLab Merge Requests (logging stubs in Phase 1).
- **Local testing support**: Standalone in-memory mock `api-server` for end-to-end development without PostgreSQL or the full VMS stack.

## Out of Scope

- **Cluster-side GitOps sync**: Syncing Git repositories into Kubernetes clusters/namespaces (handled by external GitOps tools such as ArgoCD or Flux).
- **In-cluster operational monitoring**: Observing live cluster state and reporting `operOrdinal` back to `api-server` (handled by a separate in-namespace monitor).
- **Direct mutation of target Kubernetes clusters**: Deployment Manager writes declarative manifests to Git only.
- **Control-plane persistence & user CRUD API**: Database schema, user-facing APIs, and UI (`api-server` and `console`).
- **Operating external PKI infrastructure**: Installing or administering external tools such as `cert-manager` or HashiCorp Vault; Deployment Manager integrates with them via its pluggable certificate layer rather than managing their lifecycle.

## Design

### Main Workflow & Configuration

Deployment Manager is configured via environment variables:

| Variable                  | Required | Default | Purpose                                          |
| ------------------------- | -------- | ------- | ------------------------------------------------ |
| `VMS_API_SERVER_ENDPOINT` | Yes      | —       | Base `http`/`https` URL of `api-server`          |
| `VMS_FOOTPRINT_ID`        | Yes      | —       | UUID of this Deployment Manager's Footprint      |
| `VMS_LISTEN_ADDR`         | No       | `:8085` | HTTP listen address for webhooks and probes      |
| `LOG_LEVEL`               | No       | `info`  | Log verbosity (`debug`, `info`, `warn`, `error`) |
| `LOG_FORMAT`              | No       | `text`  | Log encoding (`text` or `json`)                  |

**Startup and shutdown lifecycle:**

1. Validate environment variables and initialize structured logging.
2. Fetch the Footprint record (`GET /api/v1alpha1/footprints/{id}`) using bounded exponential backoff (up to 5 attempts) to tolerate `api-server` starting concurrently. A `404 Not Found` fails immediately.
3. Parse `Footprint.Config` (selecting the configured Git workflow while preserving provider-specific JSON fields) and initialize the template renderer, certificate resolver, and reconciler.
4. Start the background reconciler worker and HTTP server, marking `/readyz` as ready.
5. On `SIGINT`/`SIGTERM`, mark `/readyz` not-ready, gracefully drain HTTP connections, and wait for any in-flight reconciliation pass to complete.

### Exposed Webhooks API

| Endpoint                    | Purpose                                               | Responses                                                                                    |
| --------------------------- | ----------------------------------------------------- | -------------------------------------------------------------------------------------------- |
| `PUT /api/v1/webhooks/{id}` | Schedule reconciliation for a `DeploymentTarget` UUID | `202 Accepted` (enqueued), `400` (invalid UUID), `405` (wrong method), `503` (shutting down) |
| `GET /healthz`              | Liveness probe                                        | `200 OK`                                                                                     |
| `GET /readyz`               | Readiness probe                                       | `200 OK` once Footprint is loaded; `503` during startup/shutdown                             |

`api-server` derives the webhook target from the Footprint's `apiurl` (`{footprint.apiurl}/api/v1/webhooks/{deployment-target-id}`). No request body is required — the Deployment Manager always reads authoritative state from `api-server` during reconciliation.

### The Reconciliation Flow

**Queueing & Concurrency:**
Incoming webhooks enqueue the `DeploymentTarget` ID into an in-memory per-target deduplicating queue. Duplicate notifications for an already-queued target are coalesced. If a notification arrives while a target is actively reconciling, the target is marked dirty and re-reconciled immediately after the in-flight pass finishes — preventing races while never dropping updates.

**Ordinals (Single-Writer Ownership):**

| Ordinal          | Owner                 | Meaning                                                                                                                                               |
| ---------------- | --------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| `adminOrdinal`   | `api-server` (`push`) | Desired configuration ordinal; incremented on each push (clears `pendingChanges`).                                                                    |
| `currentOrdinal` | `deployment-manager`  | Ordinal currently being reconciled or last attempted by Deployment Manager (set to `adminOrdinal` on entering `updating-repo`, serializing rollouts). |
| `operOrdinal`    | In-namespace monitor  | Latest ordinal synced into the target cluster/namespace by GitOps.                                                                                    |

**Lifecycle Statuses (Owned by Deployment Manager):**

| Status             | Terminal | Meaning                                                                                                          |
| ------------------ | -------- | ---------------------------------------------------------------------------------------------------------------- |
| `never-configured` | No       | Initial state before any push or reconciliation.                                                                 |
| `updating-repo`    | No       | Reconciliation is actively in progress for `currentOrdinal` (set to `adminOrdinal` on entry).                    |
| `awaiting-review`  | No       | Changes for `currentOrdinal` were opened as a GitHub PR or GitLab MR awaiting merge; tracked periodically by DM. |
| `syncing-repo`     | No       | Changes for `currentOrdinal` are in the target branch; awaiting GitOps sync to advance `operOrdinal`.            |
| `up-to-date`       | Yes      | Cluster has converged (`operOrdinal == adminOrdinal`).                                                           |
| `sync-failed`      | Yes      | Reconciliation failed or PR/MR was rejected for `currentOrdinal`; awaits a new push (`adminOrdinal++`) to retry. |

**Reconciliation Pipeline:**

1. **Fetch & verify target**: Read `GET /api/v1alpha1/deploymenttargets/{id}` and confirm `target.Footprint` matches this instance's Footprint ID.
2. **Evaluate ordinals & status**:
    - `adminOrdinal == 0`: Skip (not pushed yet).
    - `operOrdinal == adminOrdinal`: If not already `up-to-date`, update `status = "up-to-date"` and finish without touching Git.
    - `adminOrdinal < operOrdinal`: Log an unexpected condition and skip.
    - Otherwise (`adminOrdinal > operOrdinal`), proceed to reconciliation if either:
        - `(status in ("up-to-date", "sync-failed", "never-configured") OR currentOrdinal == operOrdinal) AND currentOrdinal < adminOrdinal` (ready for next rollout), **or**
        - `status == "updating-repo" AND currentOrdinal > operOrdinal` (DM crash recovery).
    - Otherwise, do nothing (e.g., an earlier rollout is still in `syncing-repo` or `awaiting-review`, or a duplicate webhook arrived for a `sync-failed` ordinal).
3. **Mark `updating-repo`**: Set `currentOrdinal = adminOrdinal` and `status = "updating-repo"` up front to record the active rollout ordinal (a crash mid-run is recovered via the `updating-repo` rule on restart).
4. **Fetch desired state**: Retrieve all `NetworkSite`s for the target (`0..N`), their `NetworkAccessPoint`s, outgoing `NetworkLink`s, and referenced remote access points.
5. **Resolve certificates**: Request/resolve required certificate bundles for the desired state.
6. **Render manifests**: Render embedded templates selected by `NetworkSite.Version` (defaulting to `"default"`), producing a map of relative file paths to contents.
7. **Read current Git state & diff**: Read current files under `target.RepositoryPath` and compute deterministic `Added`, `Updated`, and `Deleted` file changes. If the diff is empty, skip Git writes and update `status = "syncing-repo"`.
8. **Apply Git workflow**: Execute the Footprint's workflow (`commit`, `github-pull-request`, or `gitlab-merge-request`) to publish the changes.
9. **Report outcome**:
    - On success: Update `status` to the workflow's next status (`syncing-repo` or `awaiting-review`).
    - On failure (unless shutting down): Update `status = "sync-failed"`. Since `currentOrdinal == adminOrdinal`, duplicate webhooks for the failed ordinal are skipped while the next user `push` (`adminOrdinal++`) automatically triggers a fresh attempt.

**Periodic `awaiting-review` Tracking:**
Deployment Manager periodically checks targets in `awaiting-review` to monitor the PR/MR for `currentOrdinal`:

- **Merged**: Transitions `status` to `syncing-repo` and waits for GitOps sync to advance `operOrdinal`.
- **Rejected / Closed without merge**: Transitions `status` to `sync-failed`, and if `adminOrdinal > currentOrdinal` (a newer push was already requested), enqueues the target into the deduplicating queue so the newer ordinal reconciles immediately.

### Certificate Management

Issuing and resolving certificate bundles for `DeploymentTarget` topologies is owned by the Deployment Manager through a **pluggable Certificate Management model** configured per Footprint:

- **Pipeline role**: Runs between fetching desired state and rendering templates, supplying resolved certificate artifacts/references directly to the template renderer.
- **Phase 1 state**: Currently wired with a no-op placeholder so the full pipeline can run end-to-end while providers are built.
- **Planned initial providers**:
    - **Self-signed (internal)**: Built-in certificate issuance for standalone or lightweight deployments with no external PKI dependencies.
    - **`cert-manager`**: Integration with Kubernetes `cert-manager`.
    - **HashiCorp Vault**: Integration with Vault's PKI secrets engine.
- **GitOps security**: Providers will emit GitOps-safe artifacts (e.g., `cert-manager` `Certificate` manifests, external/sealed secret references, or Skupper access grants/tokens as appropriate for the Footprint) to avoid committing unencrypted private keys to Git.

### Git Workflows

Each Footprint selects its Git delivery model via `Footprint.Config.gitWorkflow` (defaulting to `commit` if omitted; invalid values fail fast at startup):

| `gitWorkflow`          | Next Status       | Intended Behavior                                                  |
| ---------------------- | ----------------- | ------------------------------------------------------------------ |
| `commit` _(default)_   | `syncing-repo`    | Commits and pushes manifest changes directly to the target branch. |
| `github-pull-request`  | `awaiting-review` | Pushes to a branch and opens or updates a GitHub Pull Request.     |
| `gitlab-merge-request` | `awaiting-review` | Pushes to a branch and opens or updates a GitLab Merge Request.    |

In Phase 1, all three workflows are implemented as logging stubs returning an empty current repository state and their respective next status. Workflow-specific settings (repo URL, base branch, credentials, reviewers) will be decoded from each Footprint's JSON `config`.

## Usage

### Building

From `components/deployment-manager/` (requires Go 1.26+):

```bash
make build            # Build Deployment Manager binary
make build-mock-api   # Build standalone mock api-server binary
make test             # Run unit tests with race detector
make vet              # Run static analysis
```

Build the container image from the repository root:

```bash
docker build -f Containerfile --target vms-deployment-manager .
```

### Testing with the Mock Server

A standalone in-memory **mock `api-server`** (`cmd/mock-api-server`) is included for local end-to-end testing without PostgreSQL. It seeds a ready-to-use topology (1 Footprint, 1 DeploymentTarget, 2 NetworkSites `west`/`east`, 1 AccessPoint, and 1 Link), supports `-git-workflow` (`commit`, `github-pull-request`, `gitlab-merge-request`) or custom JSON fixtures via `-data <file.json>`, and automatically fires the DM webhook on both `/push` and `operordinal` updates.

**1. Start the mock `api-server` (Terminal 1):**

```bash
cd components/deployment-manager
make run-mock-api
# Or test a review-gated workflow:
# go run ./cmd/mock-api-server -git-workflow github-pull-request -log-level debug
```

**2. Start the Deployment Manager (Terminal 2):**

```bash
cd components/deployment-manager
VMS_API_SERVER_ENDPOINT=http://127.0.0.1:8086 \
VMS_FOOTPRINT_ID=11111111-1111-1111-1111-111111111111 \
LOG_LEVEL=debug \
go run ./cmd/deployment-manager
```

**3. Exercise serialized rollouts and convergence (Terminal 3):**

```bash
# Trigger a push (increments adminordinal to 2 and fires the DM webhook)
curl -s -X PUT http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222/push

# Check updated state (status: "syncing-repo", currentordinal: 2, adminordinal: 2, operordinal: 0)
curl -s http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222

# Push again while ordinal 2 is still syncing (adminordinal becomes 3; DM waits because operordinal < currentordinal)
curl -s -X PUT http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222/push
curl -s http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222

# Simulate monitor reporting operordinal=2 (auto-fires DM webhook -> DM starts rollout 3: currentordinal=3, syncing-repo)
curl -s -X PUT http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222 \
  -H "Content-Type: application/json" -d '{"operordinal": 2}'
curl -s http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222

# Simulate monitor reporting operordinal=3 (auto-fires DM webhook -> status transitions to "up-to-date")
curl -s -X PUT http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222 \
  -H "Content-Type: application/json" -d '{"operordinal": 3}'
curl -s http://127.0.0.1:8086/api/v1alpha1/deploymenttargets/22222222-2222-2222-2222-222222222222
```

## Next Steps

1. **Implement Git Workflows**: Define the Footprint `config` schema for Git repositories, implement concrete read/write flows for `commit`, `github-pull-request`, and `gitlab-merge-request`, add secure credential handling (Secrets/tokens/SSH/GitHub Apps), and implement periodic `awaiting-review` PR/MR tracking (`syncing-repo` on merge; `sync-failed` on rejection/close with dedup re-enqueue when `adminOrdinal > currentOrdinal`).
2. **Implement Pluggable Certificate Management**: Define Footprint configuration and provider selection for certificate resolution, implement the initial providers (internal self-signed, `cert-manager`, HashiCorp Vault), finalize GitOps-safe artifact delivery, and handle certificate rotation re-reconciliation.
3. **Align `api-server` ↔ Deployment Manager Communication**:
    - Add `PUT`/`PATCH /api/v1alpha1/deploymenttargets/{id}` in `api-server` for persisting `currentOrdinal` and `status`.
    - Implement `PUT /api/v1alpha1/deploymenttargets/{id}/push` (currently stubbed) to increment `adminOrdinal`, clear `pendingChanges`, and dispatch webhooks (and notify on `operOrdinal` updates).
    - Add server-side filtered endpoints (sites per target, access points/links per site, or a consolidated desired-state route) to replace client-side list filtering.
    - Add a `version` field to `NetworkSite` for template version selection.
    - Secure both directions with mutual authentication and TLS (e.g., mTLS, bearer tokens, or webhook signatures).
4. **Author Production Skupper Templates**: Replace the Phase 1 placeholder template with full versioned Skupper CRD templates (`Site`, `Listener`, `Connector`, `Link`, `AccessToken`/`AccessGrant`).
5. **Resilience, Observability & Deployment**: Add startup/periodic resync sweeps to recover missed webhooks, distinguish transient vs. terminal errors before setting `sync-failed`, expose Prometheus metrics, and add Helm/Helmfile manifests and CI checks.
