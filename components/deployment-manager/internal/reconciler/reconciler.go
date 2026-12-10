/*
Licensed to the Apache Software Foundation (ASF) under one
or more contributor license agreements.  See the NOTICE file
distributed with this work for additional information
regarding copyright ownership.  The ASF licenses this file
to you under the Apache License, Version 2.0 (the
"License"); you may not use this file except in compliance
with the License.  You may obtain a copy of the License at

  http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing,
software distributed under the License is distributed on an
"AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
KIND, either express or implied.  See the License for the
specific language governing permissions and limitations
under the License.
*/

package reconciler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/skupperproject/vms/components/deployment-manager/internal/apiclient"
	"github.com/skupperproject/vms/components/deployment-manager/internal/certs"
	"github.com/skupperproject/vms/components/deployment-manager/internal/diff"
	"github.com/skupperproject/vms/components/deployment-manager/internal/gitworkflow"
	"github.com/skupperproject/vms/components/deployment-manager/internal/templates"
)

// ErrShuttingDown is returned by Enqueue when the reconciler is stopping.
var ErrShuttingDown = errors.New("reconciler is shutting down")

// Reconciler deduplicates webhook notifications per deployment target and runs the
// desired-state fetch, cert resolution, template rendering, diff, git workflow, and status report pipeline.
type Reconciler struct {
	footprintID  string
	apiClient    apiclient.Client
	certResolver certs.Resolver
	renderer     templates.Renderer
	workflow     gitworkflow.Workflow
	logger       *slog.Logger

	mu     sync.Mutex
	queue  []string
	queued map[string]bool
	active map[string]bool
	dirty  map[string]bool
	closed bool
	notify chan struct{}
}

// New creates a Reconciler wired with its pipeline dependencies.
func New(
	footprintID string,
	apiClient apiclient.Client,
	certResolver certs.Resolver,
	renderer templates.Renderer,
	workflow gitworkflow.Workflow,
	logger *slog.Logger,
) *Reconciler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Reconciler{
		footprintID:  footprintID,
		apiClient:    apiClient,
		certResolver: certResolver,
		renderer:     renderer,
		workflow:     workflow,
		logger:       logger,
		queued:       make(map[string]bool),
		active:       make(map[string]bool),
		dirty:        make(map[string]bool),
		notify:       make(chan struct{}, 1),
	}
}

// Enqueue schedules targetID for reconciliation, coalescing duplicate notifications
// and marking in-flight targets dirty so they re-run once the current pass finishes.
func (r *Reconciler) Enqueue(targetID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.closed {
		return ErrShuttingDown
	}
	if r.active[targetID] {
		r.dirty[targetID] = true
		r.logger.Debug("marked active deployment target dirty for re-reconciliation", "target_id", targetID)
		return nil
	}
	if r.queued[targetID] {
		r.logger.Debug("deployment target already queued; coalescing notification", "target_id", targetID)
		return nil
	}

	r.queued[targetID] = true
	r.queue = append(r.queue, targetID)
	r.signal()
	r.logger.Debug("enqueued deployment target for reconciliation", "target_id", targetID)
	return nil
}

// Run processes queued deployment targets until ctx is cancelled.
func (r *Reconciler) Run(ctx context.Context) {
	r.logger.Info("reconciler worker started", "footprint_id", r.footprintID)
	defer func() {
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
		r.logger.Info("reconciler worker stopped", "footprint_id", r.footprintID)
	}()

	for {
		targetID, ok := r.popNext()
		if ok {
			if err := r.Reconcile(ctx, targetID); err != nil {
				r.logger.Error("deployment target reconciliation failed",
					"target_id", targetID,
					"error", err,
				)
			}
			r.finishActive(ctx, targetID)
			continue
		}

		select {
		case <-ctx.Done():
			return
		case <-r.notify:
		}
	}
}

// Reconcile executes a single reconciliation pass for targetID.
func (r *Reconciler) Reconcile(ctx context.Context, targetID string) error {
	r.logger.Info("starting reconciliation", "target_id", targetID)

	target, err := r.apiClient.GetDeploymentTarget(ctx, targetID)
	if err != nil {
		return fmt.Errorf("fetch deployment target: %w", err)
	}

	if target.Footprint != r.footprintID {
		return fmt.Errorf("deployment target %s belongs to footprint %s, expected %s",
			target.ID, target.Footprint, r.footprintID)
	}

	if target.AdminOrdinal == 0 {
		r.logger.Info("deployment target has no pushed ordinal yet; skipping reconciliation",
			"target_id", target.ID,
			"target_name", target.Name,
		)
		return nil
	}

	if target.OperOrdinal == target.AdminOrdinal {
		if target.Status == apiclient.StatusUpToDate && target.CurrentOrdinal == target.AdminOrdinal {
			r.logger.Info("deployment target is already up-to-date; skipping reconciliation",
				"target_id", target.ID,
				"ordinal", target.AdminOrdinal,
			)
			return nil
		}
		if err := r.apiClient.UpdateDeploymentTargetStatus(ctx, target.ID, apiclient.DeploymentTargetStatusUpdate{
			CurrentOrdinal: target.AdminOrdinal,
			Status:         apiclient.StatusUpToDate,
		}); err != nil {
			return fmt.Errorf("mark deployment target up-to-date: %w", err)
		}
		r.logger.Info("deployment target operational ordinal matches admin ordinal; marked up-to-date",
			"target_id", target.ID,
			"target_name", target.Name,
			"ordinal", target.AdminOrdinal,
		)
		return nil
	}

	if target.CurrentOrdinal == target.AdminOrdinal {
		r.logger.Info("deployment target admin ordinal already processed; skipping reconciliation",
			"target_id", target.ID,
			"target_name", target.Name,
			"ordinal", target.AdminOrdinal,
			"status", target.Status,
		)
		return nil
	}

	// Keep currentOrdinal unchanged while updating-repo is in flight so a crash before completion can re-run.
	if target.Status != apiclient.StatusUpdatingRepo {
		if err := r.apiClient.UpdateDeploymentTargetStatus(ctx, target.ID, apiclient.DeploymentTargetStatusUpdate{
			CurrentOrdinal: target.CurrentOrdinal,
			Status:         apiclient.StatusUpdatingRepo,
		}); err != nil {
			return fmt.Errorf("mark deployment target updating-repo: %w", err)
		}
	}

	desiredState, err := r.apiClient.FetchDesiredState(ctx, target)
	if err != nil {
		return r.reportSyncFailed(ctx, target, fmt.Errorf("fetch desired state: %w", err))
	}

	certBundle, err := r.certResolver.Resolve(ctx, desiredState)
	if err != nil {
		return r.reportSyncFailed(ctx, target, fmt.Errorf("resolve certificates: %w", err))
	}

	desiredFiles, err := r.renderer.Render(ctx, desiredState, certBundle)
	if err != nil {
		return r.reportSyncFailed(ctx, target, fmt.Errorf("render templates: %w", err))
	}

	currentFiles, err := r.workflow.GetCurrentState(ctx, target)
	if err != nil {
		return r.reportSyncFailed(ctx, target, fmt.Errorf("read current git state: %w", err))
	}

	changes := diff.Compute(currentFiles, desiredFiles)
	if changes.IsEmpty() {
		if err := r.apiClient.UpdateDeploymentTargetStatus(ctx, target.ID, apiclient.DeploymentTargetStatusUpdate{
			CurrentOrdinal: target.AdminOrdinal,
			Status:         apiclient.StatusSyncingRepo,
		}); err != nil {
			return fmt.Errorf("report deployment target status after empty diff: %w", err)
		}
		r.logger.Info("no repository changes detected for deployment target; marked syncing-repo",
			"target_id", target.ID,
			"target_name", target.Name,
			"admin_ordinal", target.AdminOrdinal,
		)
		return nil
	}

	result, err := r.workflow.Apply(ctx, target, changes)
	if err != nil {
		return r.reportSyncFailed(ctx, target, fmt.Errorf("apply git workflow %s: %w", r.workflow.Name(), err))
	}

	nextStatus := result.NextStatus
	if nextStatus == "" {
		nextStatus = apiclient.StatusSyncingRepo
	}

	if err := r.apiClient.UpdateDeploymentTargetStatus(ctx, target.ID, apiclient.DeploymentTargetStatusUpdate{
		CurrentOrdinal: target.AdminOrdinal,
		Status:         nextStatus,
	}); err != nil {
		return fmt.Errorf("report deployment target status: %w", err)
	}

	r.logger.Info("reconciliation completed",
		"target_id", target.ID,
		"target_name", target.Name,
		"workflow", r.workflow.Name(),
		"admin_ordinal", target.AdminOrdinal,
		"next_status", nextStatus,
	)

	return nil
}

func (r *Reconciler) reportSyncFailed(ctx context.Context, target apiclient.DeploymentTarget, cause error) error {
	// Do not record a terminal sync-failed status when aborted by shutdown/context cancellation.
	if ctx.Err() != nil {
		return cause
	}
	if err := r.apiClient.UpdateDeploymentTargetStatus(ctx, target.ID, apiclient.DeploymentTargetStatusUpdate{
		CurrentOrdinal: target.AdminOrdinal,
		Status:         apiclient.StatusSyncFailed,
	}); err != nil {
		r.logger.Error("failed to report sync-failed status",
			"target_id", target.ID,
			"admin_ordinal", target.AdminOrdinal,
			"error", err,
		)
		return fmt.Errorf("%w (also failed to report sync-failed: %w)", cause, err)
	}
	r.logger.Warn("marked deployment target sync-failed",
		"target_id", target.ID,
		"target_name", target.Name,
		"admin_ordinal", target.AdminOrdinal,
		"error", cause,
	)
	return cause
}

func (r *Reconciler) popNext() (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.queue) == 0 {
		return "", false
	}
	targetID := r.queue[0]
	r.queue = r.queue[1:]
	delete(r.queued, targetID)
	r.active[targetID] = true
	return targetID, true
}

func (r *Reconciler) finishActive(ctx context.Context, targetID string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	delete(r.active, targetID)
	if r.dirty[targetID] {
		delete(r.dirty, targetID)
		if !r.closed && ctx.Err() == nil && !r.queued[targetID] {
			r.queued[targetID] = true
			r.queue = append(r.queue, targetID)
			r.signal()
		}
	}
}

func (r *Reconciler) signal() {
	select {
	case r.notify <- struct{}{}:
	default:
	}
}
