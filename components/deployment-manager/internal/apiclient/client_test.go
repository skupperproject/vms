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

package apiclient

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func TestFootprintParseConfig(t *testing.T) {
	fp := Footprint{
		ID:     "11111111-1111-1111-1111-111111111111",
		Name:   "prod",
		Config: json.RawMessage(`{"gitWorkflow":"github-pull-request","repo":"org/repo"}`),
	}

	cfg, err := fp.ParseConfig()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.GitWorkflow != "github-pull-request" {
		t.Errorf("GitWorkflow = %q, want github-pull-request", cfg.GitWorkflow)
	}
	if len(cfg.Raw) == 0 {
		t.Errorf("expected Raw config to be preserved")
	}

	emptyFP := Footprint{ID: "11111111-1111-1111-1111-111111111111", Config: json.RawMessage("null")}
	emptyCfg, err := emptyFP.ParseConfig()
	if err != nil {
		t.Fatalf("unexpected error for null config: %v", err)
	}
	if emptyCfg.GitWorkflow != "" {
		t.Errorf("expected empty GitWorkflow, got %q", emptyCfg.GitWorkflow)
	}
}

func TestHTTPClient_GetFootprintAndTarget(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1alpha1/footprints/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "missing" {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(Footprint{
			ID:     r.PathValue("id"),
			Name:   "fp-1",
			APIURL: "http://dm:8085",
			Config: json.RawMessage(`{"gitWorkflow":"commit"}`),
		})
	})
	mux.HandleFunc("GET /api/v1alpha1/deploymenttargets/{id}", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(DeploymentTarget{
			ID:             r.PathValue("id"),
			Name:           "target-1",
			Footprint:      "11111111-1111-1111-1111-111111111111",
			RepositoryPath: "clusters/east",
			AdminOrdinal:   3,
			Status:         StatusNeverConfigured,
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := NewHTTPClient(srv.URL, srv.Client(), testLogger())

	fp, err := client.GetFootprint(context.Background(), "11111111-1111-1111-1111-111111111111")
	if err != nil {
		t.Fatalf("GetFootprint error: %v", err)
	}
	if fp.Name != "fp-1" {
		t.Errorf("fp.Name = %q, want fp-1", fp.Name)
	}

	_, err = client.GetFootprint(context.Background(), "missing")
	if !IsNotFound(err) {
		t.Fatalf("expected IsNotFound error, got %v", err)
	}

	target, err := client.GetDeploymentTarget(context.Background(), "22222222-2222-2222-2222-222222222222")
	if err != nil {
		t.Fatalf("GetDeploymentTarget error: %v", err)
	}
	if target.AdminOrdinal != 3 || target.RepositoryPath != "clusters/east" {
		t.Errorf("unexpected target: %+v", target)
	}
}

func TestHTTPClient_ListDeploymentTargetsFiltersByFootprint(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1alpha1/deploymenttargets", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]DeploymentTarget{
			{ID: "dt-1", Name: "one", Footprint: "fp-a", Status: StatusAwaitingReview},
			{ID: "dt-2", Name: "two", Footprint: "fp-b", Status: StatusAwaitingReview},
			{ID: "dt-3", Name: "three", Footprint: "fp-a", Status: StatusUpToDate},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := NewHTTPClient(srv.URL, srv.Client(), testLogger())
	targets, err := client.ListDeploymentTargets(context.Background(), "fp-a")
	if err != nil {
		t.Fatalf("ListDeploymentTargets error: %v", err)
	}
	if len(targets) != 2 || targets[0].ID != "dt-1" || targets[1].ID != "dt-3" {
		t.Errorf("unexpected targets: %+v", targets)
	}
}

func TestHTTPClient_FetchDesiredStateFiltersAndResolvesRemoteAP(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1alpha1/networksites", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]NetworkSite{
			{ID: "site-a", Name: "alpha", DeploymentTarget: "target-1"},
			{ID: "site-b", Name: "beta", DeploymentTarget: "target-other"},
		})
	})
	mux.HandleFunc("GET /api/v1alpha1/networkaccesspoints", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]NetworkAccessPoint{
			{ID: "ap-a", Name: "ap-alpha", NetworkSite: "site-a", Kind: "inter-router", Hostname: "a.example", Port: "55671"},
			{ID: "ap-b", Name: "ap-beta", NetworkSite: "site-b", Kind: "inter-router", Hostname: "b.example", Port: "55671"},
		})
	})
	mux.HandleFunc("GET /api/v1alpha1/networklinks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]NetworkLink{
			{ID: "link-1", ConnectingSite: "site-a", AccessPoint: "ap-b", Cost: 2},
			{ID: "link-2", ConnectingSite: "site-b", AccessPoint: "ap-a", Cost: 1},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := NewHTTPClient(srv.URL, srv.Client(), testLogger())
	state, err := client.FetchDesiredState(context.Background(), DeploymentTarget{ID: "target-1", Name: "t1"})
	if err != nil {
		t.Fatalf("FetchDesiredState error: %v", err)
	}

	if len(state.Sites) != 1 {
		t.Fatalf("len(state.Sites) = %d, want 1", len(state.Sites))
	}
	siteState := state.Sites[0]
	if siteState.Site.ID != "site-a" {
		t.Errorf("site ID = %q, want site-a", siteState.Site.ID)
	}
	if len(siteState.AccessPoints) != 1 || siteState.AccessPoints[0].ID != "ap-a" {
		t.Errorf("unexpected access points: %+v", siteState.AccessPoints)
	}
	if len(siteState.Links) != 1 || siteState.Links[0].ID != "link-1" {
		t.Errorf("unexpected links: %+v", siteState.Links)
	}
	remoteAP, ok := siteState.RemoteAccessPoints["ap-b"]
	if !ok || remoteAP.Hostname != "b.example" {
		t.Errorf("expected remote access point ap-b resolved, got %+v", siteState.RemoteAccessPoints)
	}
}

func TestHTTPClient_UpdateDeploymentTargetStatus(t *testing.T) {
	var received DeploymentTargetStatusUpdate
	var gotPath string

	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/v1alpha1/deploymenttargets/{id}", func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := NewHTTPClient(srv.URL, srv.Client(), testLogger())
	err := client.UpdateDeploymentTargetStatus(context.Background(), "target-1", DeploymentTargetStatusUpdate{
		CurrentOrdinal: 4,
		Status:         StatusSyncingRepo,
	})
	if err != nil {
		t.Fatalf("UpdateDeploymentTargetStatus error: %v", err)
	}
	if gotPath != "/api/v1alpha1/deploymenttargets/target-1" {
		t.Errorf("path = %q", gotPath)
	}
	if received.CurrentOrdinal != 4 || received.Status != StatusSyncingRepo {
		t.Errorf("unexpected update payload: %+v", received)
	}
}

func TestIsValidDeploymentTargetStatus(t *testing.T) {
	valid := []string{
		StatusNeverConfigured,
		StatusUpdatingRepo,
		StatusAwaitingReview,
		StatusSyncingRepo,
		StatusUpToDate,
		StatusSyncFailed,
	}
	for _, status := range valid {
		if !IsValidDeploymentTargetStatus(status) {
			t.Errorf("IsValidDeploymentTargetStatus(%q) = false, want true", status)
		}
	}

	for _, invalid := range []string{"", "unknown", "failed", "UP-TO-DATE"} {
		if IsValidDeploymentTargetStatus(invalid) {
			t.Errorf("IsValidDeploymentTargetStatus(%q) = true, want false", invalid)
		}
	}
}
