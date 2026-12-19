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
	"time"

	"github.com/skupperproject/vms/components/deployment-manager/internal/apiclient"
	"github.com/skupperproject/vms/components/deployment-manager/internal/certs"
	"github.com/skupperproject/vms/components/deployment-manager/internal/diff"
	"github.com/skupperproject/vms/components/deployment-manager/internal/gitworkflow"
	"github.com/skupperproject/vms/components/deployment-manager/internal/templates"
)

// DefaultReviewPollInterval is how often the reconciler checks awaiting-review targets.
const DefaultReviewPollInterval = 30 * time.Second

// ErrShuttingDown is returned by Enqueue when the reconciler is stopping.
var ErrShuttingDown = errors.New("reconciler is shutting down")

// Option configures optional Reconciler behavior.
type Option func(*Reconciler)

// WithReviewPollInterval overrides the periodic awaiting-review tracking interval.
// A non-positive duration disables periodic polling.
func WithReviewPollInterval(interval time.Duration) Option {
	return func(r *Reconciler) {
		r.reviewPollInterval = interval
	}
}

// Reconciler deduplicates webhook notifications per deployment target and runs the
// desired-state fetch, cert resolution, template rendering, diff, git workflow, and status report pipeline.
type Reconciler struct {
	footprintID        string
	apiClient          apiclient.Client
	certResolver       certs.Resolver
	renderer           templates.Renderer
	workflow           gitworkflow.Workflow
	logger             *slog.Logger
	reviewPollInterval time.Duration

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
	opts ...Option,
) *Reconciler {
	if logger == nil {
		logger = slog.Default()
	}
	r := &Reconciler{
		footprintID:        footprintID,
		apiClient:          apiClient,
		certResolver:       certResolver,
		renderer:           renderer,
		workflow:           workflow,
		logger:             logger,
		reviewPollInterval: DefaultReviewPollInterval,
		queued:             make(map[string]bool),
		active:             make(map[string]bool),
		dirty:              make(map[string]bool),
		notify:             make(chan struct{}, 1),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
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

// Run processes queued deployment targets and periodically tracks awaiting-review targets until ctx is cancelled.
func (r *Reconciler) Run(ctx context.Context) {
	r.logger.Info("reconciler worker started", "footprint_id", r.footprintID)
	defer func() {
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
		r.logger.Info("reconciler worker stopped", "footprint_id", r.footprintID)
	}()

	var reviewTickCh <-chan time.Time
	if _, ok := r.workflow.(gitworkflow.ReviewStatusChecker); ok && r.reviewPollInterval > 0 {
		reviewTicker := time.NewTicker(r.reviewPollInterval)
		defer reviewTicker.Stop()
		reviewTickCh = reviewTicker.C
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-reviewTickCh:
			if err := r.CheckAwaitingReviews(ctx); err != nil && ctx.Err() == nil {
				r.logger.Error("awaiting-review tracking pass failed", "error", err)
			}
		default:
		}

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
		case <-reviewTickCh:
			if err := r.CheckAwaitingReviews(ctx); err != nil && ctx.Err() == nil {
				r.logger.Error("awaiting-review tracking pass failed", "error", err)
			}
		}
	}
}

// CheckAwaitingReviews inspects deployment targets in awaiting-review for this footprint
// and transitions them when their PR/MR has been merged or rejected.
func (r *Reconciler) CheckAwaitingReviews(ctx context.Context) error {
	checker, ok := r.workflow.(gitworkflow.ReviewStatusChecker)
	if !ok {
		return nil
	}

	targets, err := r.apiClient.ListDeploymentTargets(ctx, r.footprintID)
	if err != nil {
		return fmt.Errorf("list deployment targets for review check: %w", err)
	}

	var errs []error
	for _, target := range targets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if target.Status != apiclient.StatusAwaitingReview {
			continue
		}

		state, err := checker.CheckReviewStatus(ctx, target)
		if err != nil {
			r.logger.Error("failed to check review status for deployment target",
				"target_id", target.ID,
				"target_name", target.Name,
				"current_ordinal", target.CurrentOrdinal,
				"error", err,
			)
			errs = append(errs, fmt.Errorf("check review status for target %s: %w", target.ID, err))
			continue
		}

		switch state {
		case gitworkflow.ReviewStateOpen:
			r.logger.Debug("deployment target review is still open",
				"target_id", target.ID,
				"target_name", target.Name,
				"current_ordinal", target.CurrentOrdinal,
			)
		case gitworkflow.ReviewStateMerged:
			if err := r.apiClient.UpdateDeploymentTargetStatus(ctx, target.ID, apiclient.DeploymentTargetStatusUpdate{
				CurrentOrdinal: target.CurrentOrdinal,
				Status:         apiclient.StatusSyncingRepo,
			}); err != nil {
				r.logger.Error("failed to mark merged review target syncing-repo",
					"target_id", target.ID,
					"current_ordinal", target.CurrentOrdinal,
					"error", err,
				)
				errs = append(errs, fmt.Errorf("mark target %s syncing-repo: %w", target.ID, err))
				continue
			}
			r.logger.Info("review merged; marked deployment target syncing-repo",
				"target_id", target.ID,
				"target_name", target.Name,
				"current_ordinal", target.CurrentOrdinal,
			)
			// If GitOps already synced currentOrdinal before the tracker polled, enqueue so convergence or next rollout proceeds.
			if target.OperOrdinal == target.CurrentOrdinal {
				if err := r.Enqueue(target.ID); err != nil && !errors.Is(err, ErrShuttingDown) {
					r.logger.Error("failed to enqueue target after review merge",
						"target_id", target.ID,
						"error", err,
					)
				}
			}
		case gitworkflow.ReviewStateRejected:
			if err := r.apiClient.UpdateDeploymentTargetStatus(ctx, target.ID, apiclient.DeploymentTargetStatusUpdate{
				CurrentOrdinal: target.CurrentOrdinal,
				Status:         apiclient.StatusSyncFailed,
			}); err != nil {
				r.logger.Error("failed to mark rejected review target sync-failed",
					"target_id", target.ID,
					"current_ordinal", target.CurrentOrdinal,
					"error", err,
				)
				errs = append(errs, fmt.Errorf("mark target %s sync-failed: %w", target.ID, err))
				continue
			}
			r.logger.Info("review rejected; marked deployment target sync-failed",
				"target_id", target.ID,
				"target_name", target.Name,
				"current_ordinal", target.CurrentOrdinal,
			)
			if target.AdminOrdinal > target.CurrentOrdinal {
				if err := r.Enqueue(target.ID); err != nil && !errors.Is(err, ErrShuttingDown) {
					r.logger.Error("failed to enqueue target with newer adminOrdinal after review rejection",
						"target_id", target.ID,
						"admin_ordinal", target.AdminOrdinal,
						"current_ordinal", target.CurrentOrdinal,
						"error", err,
					)
				}
			}
		default:
			r.logger.Warn("unexpected review state returned by workflow",
				"target_id", target.ID,
				"review_state", state,
			)
		}
	}

	return errors.Join(errs...)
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
		if target.Status == apiclient.StatusUpToDate {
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

	if target.AdminOrdinal < target.OperOrdinal {
		r.logger.Warn("unexpected ordinal state: adminOrdinal is less than operOrdinal; skipping reconciliation",
			"target_id", target.ID,
			"target_name", target.Name,
			"admin_ordinal", target.AdminOrdinal,
			"current_ordinal", target.CurrentOrdinal,
			"oper_ordinal", target.OperOrdinal,
			"status", target.Status,
		)
		return nil
	}

	// At this point adminOrdinal > operOrdinal. Serialize rollouts per target, allowing crash recovery from updating-repo.
	readyForNext := (isTerminalOrInitialStatus(target.Status) || target.CurrentOrdinal == target.OperOrdinal) &&
		target.CurrentOrdinal < target.AdminOrdinal
	dmRecovery := target.Status == apiclient.StatusUpdatingRepo &&
		target.CurrentOrdinal > target.OperOrdinal

	if !readyForNext && !dmRecovery {
		r.logger.Info("deployment target not eligible for reconciliation; skipping",
			"target_id", target.ID,
			"target_name", target.Name,
			"admin_ordinal", target.AdminOrdinal,
			"current_ordinal", target.CurrentOrdinal,
			"oper_ordinal", target.OperOrdinal,
			"status", target.Status,
		)
		return nil
	}

	if dmRecovery {
		r.logger.Info("recovering interrupted deployment target reconciliation",
			"target_id", target.ID,
			"target_name", target.Name,
			"admin_ordinal", target.AdminOrdinal,
			"current_ordinal", target.CurrentOrdinal,
			"oper_ordinal", target.OperOrdinal,
		)
	}

	if target.Status != apiclient.StatusUpdatingRepo || target.CurrentOrdinal != target.AdminOrdinal {
		if err := r.apiClient.UpdateDeploymentTargetStatus(ctx, target.ID, apiclient.DeploymentTargetStatusUpdate{
			CurrentOrdinal: target.AdminOrdinal,
			Status:         apiclient.StatusUpdatingRepo,
		}); err != nil {
			return fmt.Errorf("mark deployment target updating-repo: %w", err)
		}
		target.CurrentOrdinal = target.AdminOrdinal
		target.Status = apiclient.StatusUpdatingRepo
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

func isTerminalOrInitialStatus(status string) bool {
	switch status {
	case apiclient.StatusUpToDate, apiclient.StatusSyncFailed, apiclient.StatusNeverConfigured:
		return true
	default:
		return false
	}
}

func (r *Reconciler) signal() {
	select {
	case r.notify <- struct{}{}:
	default:
	}
}
