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
	"io"
	"log/slog"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/skupperproject/vms/components/deployment-manager/internal/apiclient"
	"github.com/skupperproject/vms/components/deployment-manager/internal/certs"
	"github.com/skupperproject/vms/components/deployment-manager/internal/diff"
	"github.com/skupperproject/vms/components/deployment-manager/internal/gitworkflow"
	"github.com/skupperproject/vms/components/deployment-manager/internal/mockapi"
	"github.com/skupperproject/vms/components/deployment-manager/internal/templates"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

type recordingClient struct {
	apiclient.Client
	mu      sync.Mutex
	updates []apiclient.DeploymentTargetStatusUpdate
}

func (r *recordingClient) UpdateDeploymentTargetStatus(ctx context.Context, targetID string, update apiclient.DeploymentTargetStatusUpdate) error {
	r.mu.Lock()
	r.updates = append(r.updates, update)
	r.mu.Unlock()
	return r.Client.UpdateDeploymentTargetStatus(ctx, targetID, update)
}

func (r *recordingClient) Updates() []apiclient.DeploymentTargetStatusUpdate {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]apiclient.DeploymentTargetStatusUpdate, len(r.updates))
	copy(out, r.updates)
	return out
}

func TestReconcile_EndToEndWithMockAPI(t *testing.T) {
	mockSrv := mockapi.NewServer(mockapi.DefaultData(""), testLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	client := &recordingClient{Client: apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())}
	renderer, err := templates.NewEmbeddedRenderer(testLogger())
	if err != nil {
		t.Fatalf("NewEmbeddedRenderer error: %v", err)
	}
	workflow := gitworkflow.NewCommitWorkflow(testLogger())
	rec := New(
		mockapi.DefaultFootprintID,
		client,
		certs.NewNoopResolver(testLogger()),
		renderer,
		workflow,
		testLogger(),
	)

	if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
		t.Fatalf("Reconcile error: %v", err)
	}

	updates := client.Updates()
	if len(updates) != 2 {
		t.Fatalf("status update count = %d, want 2: %+v", len(updates), updates)
	}
	if updates[0].CurrentOrdinal != 1 || updates[0].Status != apiclient.StatusUpdatingRepo {
		t.Errorf("first update = %+v, want {CurrentOrdinal:1 Status:updating-repo}", updates[0])
	}
	if updates[1].CurrentOrdinal != 1 || updates[1].Status != apiclient.StatusSyncingRepo {
		t.Errorf("second update = %+v, want {CurrentOrdinal:1 Status:syncing-repo}", updates[1])
	}

	updated, ok := mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
	if !ok {
		t.Fatalf("target not found")
	}
	if updated.CurrentOrdinal != 1 {
		t.Errorf("CurrentOrdinal = %d, want 1", updated.CurrentOrdinal)
	}
	if updated.Status != apiclient.StatusSyncingRepo {
		t.Errorf("Status = %q, want %q", updated.Status, apiclient.StatusSyncingRepo)
	}
}

func TestReconcile_SkipsWhenAdminOrdinalZero(t *testing.T) {
	data := mockapi.DefaultData("")
	data.DeploymentTargets[0].AdminOrdinal = 0
	mockSrv := mockapi.NewServer(data, testLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	client := &recordingClient{Client: apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())}
	renderer, _ := templates.NewEmbeddedRenderer(testLogger())
	wf := &noopWorkflow{}
	rec := New(mockapi.DefaultFootprintID, client, certs.NewNoopResolver(testLogger()), renderer, wf, testLogger())

	if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
		t.Fatalf("Reconcile error: %v", err)
	}
	if wf.applyCalls.Load() != 0 {
		t.Errorf("apply calls = %d, want 0", wf.applyCalls.Load())
	}
	if len(client.Updates()) != 0 {
		t.Errorf("status updates = %+v, want none", client.Updates())
	}
}

func TestReconcile_ConvergedMarksUpToDateAndSkipsSubsequentRuns(t *testing.T) {
	mockSrv := mockapi.NewServer(mockapi.DefaultData(""), testLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	client := &recordingClient{Client: apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())}
	renderer, _ := templates.NewEmbeddedRenderer(testLogger())
	wf := &noopWorkflow{}
	rec := New(mockapi.DefaultFootprintID, client, certs.NewNoopResolver(testLogger()), renderer, wf, testLogger())

	// Initial apply transitions to syncing-repo with currentOrdinal=1.
	if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
		t.Fatalf("initial Reconcile error: %v", err)
	}
	if wf.applyCalls.Load() != 1 {
		t.Fatalf("apply calls = %d, want 1", wf.applyCalls.Load())
	}

	// Simulate external GitOps tool syncing cluster and in-namespace monitor reporting operOrdinal=1.
	if !mockSrv.SetDeploymentTargetOperOrdinal(mockapi.DefaultDeploymentTargetID, 1) {
		t.Fatalf("failed to set operOrdinal")
	}

	if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
		t.Fatalf("converged Reconcile error: %v", err)
	}
	if wf.applyCalls.Load() != 1 {
		t.Errorf("apply calls after convergence = %d, want 1", wf.applyCalls.Load())
	}
	got, _ := mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
	if got.Status != apiclient.StatusUpToDate || got.CurrentOrdinal != 1 {
		t.Errorf("target after convergence = %+v, want up-to-date with currentOrdinal=1", got)
	}

	// Subsequent webhook while up-to-date should be a complete no-op.
	updatesBefore := len(client.Updates())
	if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
		t.Fatalf("up-to-date Reconcile error: %v", err)
	}
	if len(client.Updates()) != updatesBefore {
		t.Errorf("expected no status updates when already up-to-date, got %d new updates", len(client.Updates())-updatesBefore)
	}
	if wf.applyCalls.Load() != 1 {
		t.Errorf("apply calls = %d, want 1", wf.applyCalls.Load())
	}
}

func TestReconcile_SkipsWhenAdminOrdinalLessThanOperOrdinal(t *testing.T) {
	data := mockapi.DefaultData("")
	data.DeploymentTargets[0].AdminOrdinal = 1
	data.DeploymentTargets[0].CurrentOrdinal = 1
	data.DeploymentTargets[0].OperOrdinal = 2
	data.DeploymentTargets[0].Status = apiclient.StatusSyncingRepo

	mockSrv := mockapi.NewServer(data, testLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	client := &recordingClient{Client: apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())}
	renderer, _ := templates.NewEmbeddedRenderer(testLogger())
	wf := &noopWorkflow{}
	rec := New(mockapi.DefaultFootprintID, client, certs.NewNoopResolver(testLogger()), renderer, wf, testLogger())

	if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
		t.Fatalf("Reconcile error: %v", err)
	}
	if wf.applyCalls.Load() != 0 {
		t.Errorf("apply calls = %d, want 0", wf.applyCalls.Load())
	}
	if len(client.Updates()) != 0 {
		t.Errorf("status updates = %+v, want none", client.Updates())
	}
}

func TestReconcile_SerializesRolloutUntilOperOrdinalCatchesUp(t *testing.T) {
	for _, inFlightStatus := range []string{apiclient.StatusSyncingRepo, apiclient.StatusAwaitingReview} {
		t.Run(inFlightStatus, func(t *testing.T) {
			data := mockapi.DefaultData("")
			data.DeploymentTargets[0].AdminOrdinal = 2
			data.DeploymentTargets[0].CurrentOrdinal = 1
			data.DeploymentTargets[0].OperOrdinal = 0
			data.DeploymentTargets[0].Status = inFlightStatus

			mockSrv := mockapi.NewServer(data, testLogger())
			ts := httptest.NewServer(mockSrv)
			defer ts.Close()

			client := &recordingClient{Client: apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())}
			renderer, _ := templates.NewEmbeddedRenderer(testLogger())
			wf := &noopWorkflow{}
			rec := New(mockapi.DefaultFootprintID, client, certs.NewNoopResolver(testLogger()), renderer, wf, testLogger())

			// While rollout 1 is still in flight (oper=0 < current=1), rollout 2 must wait.
			if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
				t.Fatalf("in-flight Reconcile error: %v", err)
			}
			if wf.applyCalls.Load() != 0 {
				t.Errorf("apply calls while rollout 1 in flight = %d, want 0", wf.applyCalls.Load())
			}
			if len(client.Updates()) != 0 {
				t.Errorf("status updates while rollout 1 in flight = %+v, want none", client.Updates())
			}

			// Once operOrdinal catches up to currentOrdinal (1 == 1 < admin=2), rollout 2 starts immediately.
			if !mockSrv.SetDeploymentTargetOperOrdinal(mockapi.DefaultDeploymentTargetID, 1) {
				t.Fatalf("failed to set operOrdinal")
			}
			if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
				t.Fatalf("next-rollout Reconcile error: %v", err)
			}
			if wf.applyCalls.Load() != 1 {
				t.Errorf("apply calls after operOrdinal caught up = %d, want 1", wf.applyCalls.Load())
			}
			got, _ := mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
			if got.CurrentOrdinal != 2 || got.Status != apiclient.StatusSyncingRepo {
				t.Errorf("target after rollout 2 = %+v, want currentOrdinal=2 status=syncing-repo", got)
			}
		})
	}
}

func TestReconcile_RecoversFromUpdatingRepoAfterCrash(t *testing.T) {
	t.Run("same_ordinal", func(t *testing.T) {
		data := mockapi.DefaultData("")
		data.DeploymentTargets[0].AdminOrdinal = 1
		data.DeploymentTargets[0].CurrentOrdinal = 1
		data.DeploymentTargets[0].OperOrdinal = 0
		data.DeploymentTargets[0].Status = apiclient.StatusUpdatingRepo

		mockSrv := mockapi.NewServer(data, testLogger())
		ts := httptest.NewServer(mockSrv)
		defer ts.Close()

		client := &recordingClient{Client: apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())}
		renderer, _ := templates.NewEmbeddedRenderer(testLogger())
		wf := &noopWorkflow{}
		rec := New(mockapi.DefaultFootprintID, client, certs.NewNoopResolver(testLogger()), renderer, wf, testLogger())

		if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
			t.Fatalf("recovery Reconcile error: %v", err)
		}
		if wf.applyCalls.Load() != 1 {
			t.Errorf("apply calls = %d, want 1", wf.applyCalls.Load())
		}
		updates := client.Updates()
		if len(updates) != 1 || updates[0].CurrentOrdinal != 1 || updates[0].Status != apiclient.StatusSyncingRepo {
			t.Errorf("updates = %+v, want single update {CurrentOrdinal:1 Status:syncing-repo}", updates)
		}
	})

	t.Run("newer_ordinal_pushed_during_downtime", func(t *testing.T) {
		data := mockapi.DefaultData("")
		data.DeploymentTargets[0].AdminOrdinal = 2
		data.DeploymentTargets[0].CurrentOrdinal = 1
		data.DeploymentTargets[0].OperOrdinal = 0
		data.DeploymentTargets[0].Status = apiclient.StatusUpdatingRepo

		mockSrv := mockapi.NewServer(data, testLogger())
		ts := httptest.NewServer(mockSrv)
		defer ts.Close()

		client := &recordingClient{Client: apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())}
		renderer, _ := templates.NewEmbeddedRenderer(testLogger())
		wf := &noopWorkflow{}
		rec := New(mockapi.DefaultFootprintID, client, certs.NewNoopResolver(testLogger()), renderer, wf, testLogger())

		if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
			t.Fatalf("recovery Reconcile error: %v", err)
		}
		if wf.applyCalls.Load() != 1 {
			t.Errorf("apply calls = %d, want 1", wf.applyCalls.Load())
		}
		updates := client.Updates()
		if len(updates) != 2 ||
			updates[0].CurrentOrdinal != 2 || updates[0].Status != apiclient.StatusUpdatingRepo ||
			updates[1].CurrentOrdinal != 2 || updates[1].Status != apiclient.StatusSyncingRepo {
			t.Errorf("updates = %+v, want updating-repo(2) then syncing-repo(2)", updates)
		}
	})
}

func TestReconcile_SkipsWhenCurrentOrdinalAlreadyProcessed(t *testing.T) {
	statuses := []string{
		apiclient.StatusAwaitingReview,
		apiclient.StatusSyncingRepo,
		apiclient.StatusSyncFailed,
	}

	for _, status := range statuses {
		t.Run(status, func(t *testing.T) {
			data := mockapi.DefaultData("")
			data.DeploymentTargets[0].AdminOrdinal = 2
			data.DeploymentTargets[0].CurrentOrdinal = 2
			data.DeploymentTargets[0].OperOrdinal = 1
			data.DeploymentTargets[0].Status = status

			mockSrv := mockapi.NewServer(data, testLogger())
			ts := httptest.NewServer(mockSrv)
			defer ts.Close()

			client := &recordingClient{Client: apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())}
			renderer, _ := templates.NewEmbeddedRenderer(testLogger())
			wf := &noopWorkflow{}
			rec := New(mockapi.DefaultFootprintID, client, certs.NewNoopResolver(testLogger()), renderer, wf, testLogger())

			if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
				t.Fatalf("Reconcile error: %v", err)
			}
			if wf.applyCalls.Load() != 0 {
				t.Errorf("apply calls = %d, want 0", wf.applyCalls.Load())
			}
			if len(client.Updates()) != 0 {
				t.Errorf("status updates = %+v, want none", client.Updates())
			}
		})
	}
}

func TestReconcile_ReportsSyncFailedAndRecoversOnNextPush(t *testing.T) {
	mockSrv := mockapi.NewServer(mockapi.DefaultData(""), testLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	client := &recordingClient{Client: apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())}
	renderer, _ := templates.NewEmbeddedRenderer(testLogger())
	wf := &noopWorkflow{applyErr: errors.New("git remote rejected push")}
	rec := New(mockapi.DefaultFootprintID, client, certs.NewNoopResolver(testLogger()), renderer, wf, testLogger())

	// First attempt fails -> transitions updating-repo (current=1) -> sync-failed (current=1).
	err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID)
	if err == nil {
		t.Fatalf("expected reconciliation error")
	}

	got, _ := mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
	if got.Status != apiclient.StatusSyncFailed || got.CurrentOrdinal != 1 {
		t.Fatalf("target after failure = %+v, want status=sync-failed currentOrdinal=1", got)
	}
	updates := client.Updates()
	if len(updates) != 2 ||
		updates[0].Status != apiclient.StatusUpdatingRepo || updates[0].CurrentOrdinal != 1 ||
		updates[1].Status != apiclient.StatusSyncFailed || updates[1].CurrentOrdinal != 1 {
		t.Fatalf("unexpected updates after failure: %+v", updates)
	}

	// Duplicate webhook for the failed ordinal must be skipped (terminal status).
	if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
		t.Fatalf("duplicate Reconcile after sync-failed error: %v", err)
	}
	if wf.applyCalls.Load() != 1 {
		t.Errorf("apply calls after duplicate webhook = %d, want 1", wf.applyCalls.Load())
	}

	// A new push increments adminOrdinal to 2; reconciliation runs again and recovers.
	wf.applyErr = nil
	if _, ok := mockSrv.PushDeploymentTarget(mockapi.DefaultDeploymentTargetID); !ok {
		t.Fatalf("failed to push target")
	}
	if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
		t.Fatalf("recovery Reconcile error: %v", err)
	}

	got, _ = mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
	if got.AdminOrdinal != 2 || got.CurrentOrdinal != 2 || got.Status != apiclient.StatusSyncingRepo {
		t.Errorf("target after recovery = %+v, want admin=2 current=2 status=syncing-repo", got)
	}
	if wf.applyCalls.Load() != 2 {
		t.Errorf("apply calls after recovery = %d, want 2", wf.applyCalls.Load())
	}
}

func TestReconcile_DoesNotReportSyncFailedOnContextCancel(t *testing.T) {
	mockSrv := mockapi.NewServer(mockapi.DefaultData(""), testLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	client := &recordingClient{Client: apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())}
	renderer, _ := templates.NewEmbeddedRenderer(testLogger())
	wf := &noopWorkflow{
		onApply: func() error {
			cancel()
			return context.Canceled
		},
	}
	rec := New(mockapi.DefaultFootprintID, client, certs.NewNoopResolver(testLogger()), renderer, wf, testLogger())

	if err := rec.Reconcile(ctx, mockapi.DefaultDeploymentTargetID); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}

	got, _ := mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
	if got.Status != apiclient.StatusUpdatingRepo || got.CurrentOrdinal != 1 {
		t.Errorf("target after cancel = %+v, want status=updating-repo currentOrdinal=1", got)
	}

	// A subsequent pass after restart recovers from updating-repo because currentOrdinal > operOrdinal.
	wf.onApply = nil
	if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
		t.Fatalf("recovery Reconcile after cancel error: %v", err)
	}
	got, _ = mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
	if got.Status != apiclient.StatusSyncingRepo || got.CurrentOrdinal != 1 {
		t.Errorf("target after recovery = %+v, want status=syncing-repo currentOrdinal=1", got)
	}
}

func TestReconcile_EmptyDiffAdvancesCurrentOrdinal(t *testing.T) {
	mockSrv := mockapi.NewServer(mockapi.DefaultData(""), testLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	client := apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())
	renderer, err := templates.NewEmbeddedRenderer(testLogger())
	if err != nil {
		t.Fatalf("NewEmbeddedRenderer error: %v", err)
	}

	// Pre-render the desired files so GetCurrentState returns the exact same map (empty diff).
	target, _ := mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
	desired, err := client.FetchDesiredState(context.Background(), target)
	if err != nil {
		t.Fatalf("FetchDesiredState error: %v", err)
	}
	existingFiles, err := renderer.Render(context.Background(), desired, certs.Bundle{})
	if err != nil {
		t.Fatalf("Render error: %v", err)
	}

	wf := &noopWorkflow{currentFiles: existingFiles}
	rec := New(mockapi.DefaultFootprintID, client, certs.NewNoopResolver(testLogger()), renderer, wf, testLogger())

	if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err != nil {
		t.Fatalf("Reconcile error: %v", err)
	}
	if wf.applyCalls.Load() != 0 {
		t.Errorf("apply calls = %d, want 0 for empty diff", wf.applyCalls.Load())
	}

	got, _ := mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
	if got.CurrentOrdinal != 1 || got.Status != apiclient.StatusSyncingRepo {
		t.Errorf("target after empty diff = %+v, want currentOrdinal=1 status=syncing-repo", got)
	}
}

func TestReconcile_RejectsWrongFootprint(t *testing.T) {
	mockSrv := mockapi.NewServer(mockapi.DefaultData(""), testLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	client := apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())
	renderer, _ := templates.NewEmbeddedRenderer(testLogger())
	rec := New(
		"99999999-9999-9999-9999-999999999999",
		client,
		certs.NewNoopResolver(testLogger()),
		renderer,
		gitworkflow.NewCommitWorkflow(testLogger()),
		testLogger(),
	)

	if err := rec.Reconcile(context.Background(), mockapi.DefaultDeploymentTargetID); err == nil {
		t.Fatalf("expected footprint mismatch error")
	}
}

type blockingClient struct {
	apiclient.Client
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (b *blockingClient) GetDeploymentTarget(ctx context.Context, targetID string) (apiclient.DeploymentTarget, error) {
	target, err := b.Client.GetDeploymentTarget(ctx, targetID)
	n := b.calls.Add(1)
	if n == 1 {
		close(b.started)
		<-b.release
	}
	return target, err
}

type noopWorkflow struct {
	applyCalls   atomic.Int32
	applyErr     error
	onApply      func() error
	currentFiles map[string][]byte
}

func (n *noopWorkflow) Name() string { return "test" }
func (n *noopWorkflow) GetCurrentState(_ context.Context, _ apiclient.DeploymentTarget) (map[string][]byte, error) {
	if n.currentFiles != nil {
		return n.currentFiles, nil
	}
	return map[string][]byte{}, nil
}
func (n *noopWorkflow) Apply(_ context.Context, _ apiclient.DeploymentTarget, _ diff.ChangeSet) (gitworkflow.Result, error) {
	n.applyCalls.Add(1)
	if n.onApply != nil {
		if err := n.onApply(); err != nil {
			return gitworkflow.Result{}, err
		}
	}
	if n.applyErr != nil {
		return gitworkflow.Result{}, n.applyErr
	}
	return gitworkflow.Result{NextStatus: apiclient.StatusSyncingRepo}, nil
}

func TestReconciler_CoalescesAndRerunsDirtyTarget(t *testing.T) {
	mockSrv := mockapi.NewServer(mockapi.DefaultData(""), testLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	bc := &blockingClient{
		Client:  apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger()),
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	renderer, _ := templates.NewEmbeddedRenderer(testLogger())
	wf := &noopWorkflow{}
	rec := New(
		mockapi.DefaultFootprintID,
		bc,
		certs.NewNoopResolver(testLogger()),
		renderer,
		wf,
		testLogger(),
	)

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		rec.Run(ctx)
	}()

	if err := rec.Enqueue(mockapi.DefaultDeploymentTargetID); err != nil {
		t.Fatalf("first enqueue failed: %v", err)
	}

	<-bc.started
	// Simulate a new push arriving alongside duplicate webhooks while the first pass is in flight;
	// they should coalesce into a single dirty re-run. Because rollout 1 is still syncing (oper=0),
	// the dirty re-run inspects the target and waits until operOrdinal catches up.
	if _, ok := mockSrv.PushDeploymentTarget(mockapi.DefaultDeploymentTargetID); !ok {
		t.Fatalf("failed to push target")
	}
	_ = rec.Enqueue(mockapi.DefaultDeploymentTargetID)
	_ = rec.Enqueue(mockapi.DefaultDeploymentTargetID)
	close(bc.release)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if bc.calls.Load() == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if got := bc.calls.Load(); got != 2 {
		t.Fatalf("GetDeploymentTarget calls = %d, want 2 (initial + single coalesced dirty re-run)", got)
	}
	if got := wf.applyCalls.Load(); got != 1 {
		t.Fatalf("apply calls while rollout 1 still syncing = %d, want 1", got)
	}

	// Once operOrdinal reaches 1, the next webhook reconciles the queued adminOrdinal=2.
	if !mockSrv.SetDeploymentTargetOperOrdinal(mockapi.DefaultDeploymentTargetID, 1) {
		t.Fatalf("failed to set operOrdinal")
	}
	if err := rec.Enqueue(mockapi.DefaultDeploymentTargetID); err != nil {
		t.Fatalf("enqueue after operOrdinal update failed: %v", err)
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if wf.applyCalls.Load() == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	wg.Wait()

	if got := wf.applyCalls.Load(); got != 2 {
		t.Errorf("apply calls = %d, want 2", got)
	}
	if got := bc.calls.Load(); got != 3 {
		t.Errorf("GetDeploymentTarget calls = %d, want 3", got)
	}
	target, _ := mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
	if target.CurrentOrdinal != 2 || target.Status != apiclient.StatusSyncingRepo {
		t.Errorf("final target = %+v, want currentOrdinal=2 status=syncing-repo", target)
	}
	if err := rec.Enqueue(mockapi.DefaultDeploymentTargetID); err != ErrShuttingDown {
		t.Errorf("Enqueue after shutdown = %v, want ErrShuttingDown", err)
	}
}

type reviewStubWorkflow struct {
	mu           sync.Mutex
	nextStatus   string
	reviewStates map[int]gitworkflow.ReviewState
	applyCalls   atomic.Int32
}

func (w *reviewStubWorkflow) Name() string { return gitworkflow.TypeGitHubPullRequest }
func (w *reviewStubWorkflow) GetCurrentState(_ context.Context, _ apiclient.DeploymentTarget) (map[string][]byte, error) {
	return map[string][]byte{}, nil
}
func (w *reviewStubWorkflow) Apply(_ context.Context, _ apiclient.DeploymentTarget, _ diff.ChangeSet) (gitworkflow.Result, error) {
	w.applyCalls.Add(1)
	status := w.nextStatus
	if status == "" {
		status = apiclient.StatusAwaitingReview
	}
	return gitworkflow.Result{NextStatus: status}, nil
}
func (w *reviewStubWorkflow) CheckReviewStatus(_ context.Context, target apiclient.DeploymentTarget) (gitworkflow.ReviewState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if state, ok := w.reviewStates[target.CurrentOrdinal]; ok {
		return state, nil
	}
	return gitworkflow.ReviewStateOpen, nil
}

func TestReconciler_CheckAwaitingReviews(t *testing.T) {
	t.Run("open_keeps_awaiting_review", func(t *testing.T) {
		data := mockapi.DefaultData("")
		data.DeploymentTargets[0].AdminOrdinal = 1
		data.DeploymentTargets[0].CurrentOrdinal = 1
		data.DeploymentTargets[0].OperOrdinal = 0
		data.DeploymentTargets[0].Status = apiclient.StatusAwaitingReview

		mockSrv := mockapi.NewServer(data, testLogger())
		ts := httptest.NewServer(mockSrv)
		defer ts.Close()

		client := &recordingClient{Client: apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())}
		renderer, _ := templates.NewEmbeddedRenderer(testLogger())
		wf := &reviewStubWorkflow{reviewStates: map[int]gitworkflow.ReviewState{1: gitworkflow.ReviewStateOpen}}
		rec := New(mockapi.DefaultFootprintID, client, certs.NewNoopResolver(testLogger()), renderer, wf, testLogger())

		if err := rec.CheckAwaitingReviews(context.Background()); err != nil {
			t.Fatalf("CheckAwaitingReviews error: %v", err)
		}
		if len(client.Updates()) != 0 {
			t.Errorf("expected no status updates for open PR, got %+v", client.Updates())
		}
	})

	t.Run("merged_transitions_to_syncing_repo", func(t *testing.T) {
		data := mockapi.DefaultData("")
		data.DeploymentTargets[0].AdminOrdinal = 1
		data.DeploymentTargets[0].CurrentOrdinal = 1
		data.DeploymentTargets[0].OperOrdinal = 0
		data.DeploymentTargets[0].Status = apiclient.StatusAwaitingReview

		mockSrv := mockapi.NewServer(data, testLogger())
		ts := httptest.NewServer(mockSrv)
		defer ts.Close()

		client := &recordingClient{Client: apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())}
		renderer, _ := templates.NewEmbeddedRenderer(testLogger())
		wf := &reviewStubWorkflow{reviewStates: map[int]gitworkflow.ReviewState{1: gitworkflow.ReviewStateMerged}}
		rec := New(mockapi.DefaultFootprintID, client, certs.NewNoopResolver(testLogger()), renderer, wf, testLogger())

		if err := rec.CheckAwaitingReviews(context.Background()); err != nil {
			t.Fatalf("CheckAwaitingReviews error: %v", err)
		}
		got, _ := mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
		if got.Status != apiclient.StatusSyncingRepo || got.CurrentOrdinal != 1 {
			t.Errorf("target after merge = %+v, want status=syncing-repo currentOrdinal=1", got)
		}
		if _, queued := rec.popNext(); queued {
			t.Errorf("expected target not to be enqueued while operOrdinal < currentOrdinal")
		}
	})

	t.Run("rejected_without_newer_push_marks_sync_failed_without_enqueue", func(t *testing.T) {
		data := mockapi.DefaultData("")
		data.DeploymentTargets[0].AdminOrdinal = 1
		data.DeploymentTargets[0].CurrentOrdinal = 1
		data.DeploymentTargets[0].OperOrdinal = 0
		data.DeploymentTargets[0].Status = apiclient.StatusAwaitingReview

		mockSrv := mockapi.NewServer(data, testLogger())
		ts := httptest.NewServer(mockSrv)
		defer ts.Close()

		client := &recordingClient{Client: apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())}
		renderer, _ := templates.NewEmbeddedRenderer(testLogger())
		wf := &reviewStubWorkflow{reviewStates: map[int]gitworkflow.ReviewState{1: gitworkflow.ReviewStateRejected}}
		rec := New(mockapi.DefaultFootprintID, client, certs.NewNoopResolver(testLogger()), renderer, wf, testLogger())

		if err := rec.CheckAwaitingReviews(context.Background()); err != nil {
			t.Fatalf("CheckAwaitingReviews error: %v", err)
		}
		got, _ := mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
		if got.Status != apiclient.StatusSyncFailed || got.CurrentOrdinal != 1 {
			t.Errorf("target after rejection = %+v, want status=sync-failed currentOrdinal=1", got)
		}
		if _, queued := rec.popNext(); queued {
			t.Errorf("expected target not to be enqueued when adminOrdinal == currentOrdinal")
		}
	})

	t.Run("rejected_with_newer_admin_ordinal_enqueues_and_reconciles", func(t *testing.T) {
		data := mockapi.DefaultData("")
		data.DeploymentTargets[0].AdminOrdinal = 2
		data.DeploymentTargets[0].CurrentOrdinal = 1
		data.DeploymentTargets[0].OperOrdinal = 0
		data.DeploymentTargets[0].Status = apiclient.StatusAwaitingReview

		mockSrv := mockapi.NewServer(data, testLogger())
		ts := httptest.NewServer(mockSrv)
		defer ts.Close()

		client := apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())
		renderer, _ := templates.NewEmbeddedRenderer(testLogger())
		wf := &reviewStubWorkflow{
			nextStatus: apiclient.StatusAwaitingReview,
			reviewStates: map[int]gitworkflow.ReviewState{
				1: gitworkflow.ReviewStateRejected,
				2: gitworkflow.ReviewStateOpen,
			},
		}
		rec := New(
			mockapi.DefaultFootprintID,
			client,
			certs.NewNoopResolver(testLogger()),
			renderer,
			wf,
			testLogger(),
			WithReviewPollInterval(20*time.Millisecond),
		)

		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec.Run(ctx)
		}()

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			got, _ := mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
			if got.CurrentOrdinal == 2 && got.Status == apiclient.StatusAwaitingReview {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		cancel()
		wg.Wait()

		got, _ := mockSrv.GetDeploymentTarget(mockapi.DefaultDeploymentTargetID)
		if got.CurrentOrdinal != 2 || got.Status != apiclient.StatusAwaitingReview {
			t.Fatalf("final target = %+v, want currentOrdinal=2 status=awaiting-review", got)
		}
		if wf.applyCalls.Load() != 1 {
			t.Errorf("apply calls = %d, want 1", wf.applyCalls.Load())
		}
	})
}
