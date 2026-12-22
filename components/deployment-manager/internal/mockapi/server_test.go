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

package mockapi

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/skupperproject/vms/components/deployment-manager/internal/apiclient"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestMockServer_WorksWithAPIClient(t *testing.T) {
	mockSrv := NewServer(DefaultData(""), discardLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	client := apiclient.NewHTTPClient(ts.URL, ts.Client(), discardLogger())

	fp, err := client.GetFootprint(context.Background(), DefaultFootprintID)
	if err != nil {
		t.Fatalf("GetFootprint error: %v", err)
	}
	if fp.Name != "mock-footprint" {
		t.Errorf("fp.Name = %q, want mock-footprint", fp.Name)
	}

	target, err := client.GetDeploymentTarget(context.Background(), DefaultDeploymentTargetID)
	if err != nil {
		t.Fatalf("GetDeploymentTarget error: %v", err)
	}

	desired, err := client.FetchDesiredState(context.Background(), target)
	if err != nil {
		t.Fatalf("FetchDesiredState error: %v", err)
	}
	if len(desired.Sites) != 2 {
		t.Fatalf("len(desired.Sites) = %d, want 2", len(desired.Sites))
	}

	if err := client.UpdateDeploymentTargetStatus(context.Background(), target.ID, apiclient.DeploymentTargetStatusUpdate{
		CurrentOrdinal: 1,
		Status:         apiclient.StatusSyncingRepo,
	}); err != nil {
		t.Fatalf("UpdateDeploymentTargetStatus error: %v", err)
	}

	updated, ok := mockSrv.GetDeploymentTarget(target.ID)
	if !ok {
		t.Fatalf("target not found")
	}
	if updated.CurrentOrdinal != 1 || updated.Status != apiclient.StatusSyncingRepo {
		t.Errorf("unexpected updated target: %+v", updated)
	}
}

func TestMockServer_PushIncrementsOrdinalAndCallsWebhook(t *testing.T) {
	var webhookCalls atomic.Int32
	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/api/v1/webhooks/"+DefaultDeploymentTargetID {
			webhookCalls.Add(1)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer webhookSrv.Close()

	mockSrv := NewServer(DefaultData(webhookSrv.URL), discardLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	req, err := http.NewRequest(http.MethodPut, ts.URL+"/api/v1alpha1/deploymenttargets/"+DefaultDeploymentTargetID+"/push", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("push request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if webhookCalls.Load() != 1 {
		t.Errorf("webhook calls = %d, want 1", webhookCalls.Load())
	}

	updated, _ := mockSrv.GetDeploymentTarget(DefaultDeploymentTargetID)
	if updated.AdminOrdinal != 2 {
		t.Errorf("AdminOrdinal = %d, want 2", updated.AdminOrdinal)
	}
	if updated.PendingChanges {
		t.Errorf("PendingChanges = true, want false")
	}
}

func TestMockServer_UpdateStatusValidationAndOperOrdinal(t *testing.T) {
	mockSrv := NewServer(DefaultData(""), discardLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	client := apiclient.NewHTTPClient(ts.URL, ts.Client(), discardLogger())

	// Accept sync-failed status update.
	if err := client.UpdateDeploymentTargetStatus(context.Background(), DefaultDeploymentTargetID, apiclient.DeploymentTargetStatusUpdate{
		CurrentOrdinal: 1,
		Status:         apiclient.StatusSyncFailed,
	}); err != nil {
		t.Fatalf("UpdateDeploymentTargetStatus(sync-failed) error: %v", err)
	}

	got, ok := mockSrv.GetDeploymentTarget(DefaultDeploymentTargetID)
	if !ok {
		t.Fatalf("target not found")
	}
	if got.CurrentOrdinal != 1 || got.Status != apiclient.StatusSyncFailed || got.OperOrdinal != 0 {
		t.Errorf("unexpected target after sync-failed update: %+v", got)
	}

	// Simulate in-namespace monitor updating operordinal without clobbering currentordinal/status.
	req, err := http.NewRequest(
		http.MethodPut,
		ts.URL+"/api/v1alpha1/deploymenttargets/"+DefaultDeploymentTargetID,
		bytes.NewBufferString(`{"operordinal":1}`),
	)
	if err != nil {
		t.Fatalf("build operordinal request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("operordinal request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("operordinal update status = %d, want 200", resp.StatusCode)
	}

	got, _ = mockSrv.GetDeploymentTarget(DefaultDeploymentTargetID)
	if got.OperOrdinal != 1 || got.CurrentOrdinal != 1 || got.Status != apiclient.StatusSyncFailed {
		t.Errorf("unexpected target after operordinal update: %+v", got)
	}

	// Reject unknown status values.
	badReq, err := http.NewRequest(
		http.MethodPut,
		ts.URL+"/api/v1alpha1/deploymenttargets/"+DefaultDeploymentTargetID,
		bytes.NewBufferString(`{"status":"not-a-real-status"}`),
	)
	if err != nil {
		t.Fatalf("build invalid status request: %v", err)
	}
	badReq.Header.Set("Content-Type", "application/json")
	badResp, err := ts.Client().Do(badReq)
	if err != nil {
		t.Fatalf("invalid status request: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid status code = %d, want 400", badResp.StatusCode)
	}
}

func TestMockServer_OperOrdinalUpdateNotifiesWebhookOnlyWhenChanged(t *testing.T) {
	var webhookCalls atomic.Int32
	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/api/v1/webhooks/"+DefaultDeploymentTargetID {
			webhookCalls.Add(1)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer webhookSrv.Close()

	mockSrv := NewServer(DefaultData(webhookSrv.URL), discardLogger())
	ts := httptest.NewServer(mockSrv)
	defer ts.Close()

	client := apiclient.NewHTTPClient(ts.URL, ts.Client(), discardLogger())

	// DM updating currentordinal/status must not trigger a webhook feedback loop.
	if err := client.UpdateDeploymentTargetStatus(context.Background(), DefaultDeploymentTargetID, apiclient.DeploymentTargetStatusUpdate{
		CurrentOrdinal: 1,
		Status:         apiclient.StatusSyncingRepo,
	}); err != nil {
		t.Fatalf("UpdateDeploymentTargetStatus error: %v", err)
	}
	if webhookCalls.Load() != 0 {
		t.Fatalf("webhook calls after status update = %d, want 0", webhookCalls.Load())
	}

	// Monitor updating operordinal to a new value fires the webhook.
	putOper := func(body string) {
		t.Helper()
		req, err := http.NewRequest(
			http.MethodPut,
			ts.URL+"/api/v1alpha1/deploymenttargets/"+DefaultDeploymentTargetID,
			bytes.NewBufferString(body),
		)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("put request: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
	}

	putOper(`{"operordinal":1}`)
	if webhookCalls.Load() != 1 {
		t.Fatalf("webhook calls after operordinal change = %d, want 1", webhookCalls.Load())
	}

	// Reporting the same operordinal again does not fire a redundant webhook.
	putOper(`{"operordinal":1}`)
	if webhookCalls.Load() != 1 {
		t.Fatalf("webhook calls after duplicate operordinal = %d, want 1", webhookCalls.Load())
	}
}
