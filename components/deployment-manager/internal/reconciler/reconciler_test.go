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

func TestReconcile_EndToEndWithMockAPI(t *testing.T) {
	mockSrv := mockapi.NewServer(mockapi.DefaultData(""), testLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	client := apiclient.NewHTTPClient(ts.URL, ts.Client(), testLogger())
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
	n := b.calls.Add(1)
	if n == 1 {
		close(b.started)
		<-b.release
	}
	return b.Client.GetDeploymentTarget(ctx, targetID)
}

type noopWorkflow struct {
	applyCalls atomic.Int32
}

func (n *noopWorkflow) Name() string { return "test" }
func (n *noopWorkflow) GetCurrentState(_ context.Context, _ apiclient.DeploymentTarget) (map[string][]byte, error) {
	return map[string][]byte{}, nil
}
func (n *noopWorkflow) Apply(_ context.Context, _ apiclient.DeploymentTarget, _ diff.ChangeSet) (gitworkflow.Result, error) {
	n.applyCalls.Add(1)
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
	// Multiple webhooks while the first pass is in flight should coalesce into a single re-run.
	_ = rec.Enqueue(mockapi.DefaultDeploymentTargetID)
	_ = rec.Enqueue(mockapi.DefaultDeploymentTargetID)
	close(bc.release)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if wf.applyCalls.Load() == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	wg.Wait()

	if got := wf.applyCalls.Load(); got != 2 {
		t.Errorf("apply calls = %d, want 2 (initial + coalesced dirty re-run)", got)
	}
	if err := rec.Enqueue(mockapi.DefaultDeploymentTargetID); err != ErrShuttingDown {
		t.Errorf("Enqueue after shutdown = %v, want ErrShuttingDown", err)
	}
}
