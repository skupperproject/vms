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
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/skupperproject/vms/components/deployment-manager/internal/apiclient"
)

// Default deterministic UUIDs for the built-in mock topology.
const (
	DefaultFootprintID        = "11111111-1111-1111-1111-111111111111"
	DefaultDeploymentTargetID = "22222222-2222-2222-2222-222222222222"
	DefaultNetworkID          = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	DefaultLocationWestID     = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbb1"
	DefaultLocationEastID     = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbb2"
	DefaultSiteWestID         = "33333333-3333-3333-3333-333333333331"
	DefaultSiteEastID         = "33333333-3333-3333-3333-333333333332"
	DefaultAccessPointID      = "44444444-4444-4444-4444-444444444441"
	DefaultLinkID             = "55555555-5555-5555-5555-555555555551"
)

// Data represents the in-memory state served by the mock api-server.
type Data struct {
	Footprints          []apiclient.Footprint          `json:"footprints"`
	DeploymentTargets   []apiclient.DeploymentTarget   `json:"deploymenttargets"`
	NetworkSites        []apiclient.NetworkSite        `json:"networksites"`
	NetworkAccessPoints []apiclient.NetworkAccessPoint `json:"networkaccesspoints"`
	NetworkLinks        []apiclient.NetworkLink        `json:"networklinks"`
}

// DefaultData returns a ready-to-use topology for local development and testing.
func DefaultData(webhookBaseURL string) Data {
	return Data{
		Footprints: []apiclient.Footprint{
			{
				ID:     DefaultFootprintID,
				Name:   "mock-footprint",
				APIURL: strings.TrimRight(webhookBaseURL, "/"),
				Config: json.RawMessage(`{"gitWorkflow":"commit"}`),
			},
		},
		DeploymentTargets: []apiclient.DeploymentTarget{
			{
				ID:             DefaultDeploymentTargetID,
				Name:           "mock-target",
				Footprint:      DefaultFootprintID,
				RepositoryPath: "deployments/mock-target",
				AdminOrdinal:   1,
				OperOrdinal:    0,
				CurrentOrdinal: 0,
				PendingChanges: true,
				Status:         apiclient.StatusNeverConfigured,
			},
		},
		NetworkSites: []apiclient.NetworkSite{
			{
				ID:               DefaultSiteWestID,
				Name:             "west",
				Edge:             false,
				Network:          DefaultNetworkID,
				Location:         DefaultLocationWestID,
				DeploymentTarget: DefaultDeploymentTargetID,
				Version:          "default",
			},
			{
				ID:               DefaultSiteEastID,
				Name:             "east",
				Edge:             false,
				Network:          DefaultNetworkID,
				Location:         DefaultLocationEastID,
				DeploymentTarget: DefaultDeploymentTargetID,
				Version:          "default",
			},
		},
		NetworkAccessPoints: []apiclient.NetworkAccessPoint{
			{
				ID:          DefaultAccessPointID,
				Name:        "west-inter-router",
				NetworkSite: DefaultSiteWestID,
				Kind:        "inter-router",
				Hostname:    "west.example.local",
				Port:        "55671",
			},
		},
		NetworkLinks: []apiclient.NetworkLink{
			{
				ID:             DefaultLinkID,
				AccessPoint:    DefaultAccessPointID,
				ConnectingSite: DefaultSiteEastID,
				Cost:           1,
			},
		},
	}
}

// LoadDataFromFile decodes mock api-server fixture data from a JSON file.
func LoadDataFromFile(path string) (Data, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Data{}, fmt.Errorf("read mock data file %s: %w", path, err)
	}
	var data Data
	if err := json.Unmarshal(raw, &data); err != nil {
		return Data{}, fmt.Errorf("parse mock data file %s: %w", path, err)
	}
	return data, nil
}

// Server is a lightweight in-memory mock of the VMS api-server.
type Server struct {
	mu         sync.RWMutex
	data       Data
	logger     *slog.Logger
	httpClient *http.Client
	mux        *http.ServeMux
}

// NewServer creates a mock api-server HTTP handler backed by data.
func NewServer(data Data, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		data:       data,
		logger:     logger,
		httpClient: &http.Client{Timeout: 5 * time.Second},
		mux:        http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.logger.Debug("mock api-server request", "method", r.Method, "path", r.URL.RequestURI())
	s.mux.ServeHTTP(w, r)
}

// GetDeploymentTarget returns a copy of the target state for test assertions.
func (s *Server) GetDeploymentTarget(id string) (apiclient.DeploymentTarget, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, dt := range s.data.DeploymentTargets {
		if dt.ID == id {
			return dt, true
		}
	}
	return apiclient.DeploymentTarget{}, false
}

// SetDeploymentTargetOperOrdinal simulates the in-namespace monitor reporting the deployed operOrdinal.
func (s *Server) SetDeploymentTargetOperOrdinal(id string, operOrdinal int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.DeploymentTargets {
		if s.data.DeploymentTargets[i].ID == id {
			s.data.DeploymentTargets[i].OperOrdinal = operOrdinal
			return true
		}
	}
	return false
}

// PushDeploymentTarget increments adminordinal and clears pendingchanges for id, returning the updated target.
func (s *Server) PushDeploymentTarget(id string) (apiclient.DeploymentTarget, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.DeploymentTargets {
		if s.data.DeploymentTargets[i].ID == id {
			s.data.DeploymentTargets[i].AdminOrdinal++
			s.data.DeploymentTargets[i].PendingChanges = false
			return s.data.DeploymentTargets[i], true
		}
	}
	return apiclient.DeploymentTarget{}, false
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	s.mux.HandleFunc("GET /api/v1alpha1/footprints", s.handleListFootprints)
	s.mux.HandleFunc("GET /api/v1alpha1/footprints/{id}", s.handleReadFootprint)

	s.mux.HandleFunc("GET /api/v1alpha1/deploymenttargets", s.handleListDeploymentTargets)
	s.mux.HandleFunc("GET /api/v1alpha1/deploymenttargets/{id}", s.handleReadDeploymentTarget)
	s.mux.HandleFunc("PUT /api/v1alpha1/deploymenttargets/{id}", s.handleUpdateDeploymentTarget)
	s.mux.HandleFunc("PUT /api/v1alpha1/deploymenttargets/{id}/push", s.handlePushDeploymentTarget)

	s.mux.HandleFunc("GET /api/v1alpha1/networksites", s.handleListNetworkSites)
	s.mux.HandleFunc("GET /api/v1alpha1/networksites/{id}", s.handleReadNetworkSite)
	s.mux.HandleFunc("GET /api/v1alpha1/networksites/{id}/networkaccesspoints", s.handleListSiteAccessPoints)
	s.mux.HandleFunc("GET /api/v1alpha1/networksites/{id}/networklinks", s.handleListSiteLinks)

	s.mux.HandleFunc("GET /api/v1alpha1/networkaccesspoints", s.handleListAccessPoints)
	s.mux.HandleFunc("GET /api/v1alpha1/networkaccesspoints/{id}", s.handleReadAccessPoint)

	s.mux.HandleFunc("GET /api/v1alpha1/networklinks", s.handleListLinks)
	s.mux.HandleFunc("GET /api/v1alpha1/networklinks/{id}", s.handleReadLink)
}

func (s *Server) handleListFootprints(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	writeJSON(w, http.StatusOK, nonNilSlice(s.data.Footprints))
}

func (s *Server) handleReadFootprint(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, fp := range s.data.Footprints {
		if fp.ID == id {
			writeJSON(w, http.StatusOK, fp)
			return
		}
	}
	writeError(w, http.StatusNotFound, fmt.Sprintf("Footprint not found: %s", id))
}

func (s *Server) handleListDeploymentTargets(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	writeJSON(w, http.StatusOK, nonNilSlice(s.data.DeploymentTargets))
}

func (s *Server) handleReadDeploymentTarget(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, dt := range s.data.DeploymentTargets {
		if dt.ID == id {
			writeJSON(w, http.StatusOK, dt)
			return
		}
	}
	writeError(w, http.StatusNotFound, fmt.Sprintf("Deployment target not found: %s", id))
}

type deploymentTargetUpdateRequest struct {
	CurrentOrdinal *int   `json:"currentordinal,omitempty"`
	OperOrdinal    *int   `json:"operordinal,omitempty"`
	Status         string `json:"status,omitempty"`
}

func (s *Server) handleUpdateDeploymentTarget(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var update deploymentTargetUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid JSON payload: %v", err))
		return
	}
	if update.Status != "" && !apiclient.IsValidDeploymentTargetStatus(update.Status) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid deployment target status: %s", update.Status))
		return
	}

	var (
		updated    apiclient.DeploymentTarget
		found      bool
		webhookURL string
	)

	s.mu.Lock()
	for i := range s.data.DeploymentTargets {
		if s.data.DeploymentTargets[i].ID == id {
			prevOperOrdinal := s.data.DeploymentTargets[i].OperOrdinal
			if update.CurrentOrdinal != nil {
				s.data.DeploymentTargets[i].CurrentOrdinal = *update.CurrentOrdinal
			}
			if update.OperOrdinal != nil {
				s.data.DeploymentTargets[i].OperOrdinal = *update.OperOrdinal
			}
			if update.Status != "" {
				s.data.DeploymentTargets[i].Status = update.Status
			}
			updated = s.data.DeploymentTargets[i]
			found = true
			if update.OperOrdinal != nil && updated.OperOrdinal != prevOperOrdinal {
				webhookURL = s.webhookURLForFootprintLocked(updated.Footprint, id)
			}
			break
		}
	}
	s.mu.Unlock()

	if !found {
		writeError(w, http.StatusNotFound, fmt.Sprintf("Deployment target not found: %s", id))
		return
	}

	s.logger.Info("mock api-server updated deployment target",
		"target_id", id,
		"current_ordinal", updated.CurrentOrdinal,
		"oper_ordinal", updated.OperOrdinal,
		"status", updated.Status,
	)

	if webhookURL != "" {
		if err := s.notifyWebhook(r.Context(), webhookURL); err != nil {
			s.logger.Warn("failed to notify deployment manager webhook after operordinal update",
				"webhook_url", webhookURL,
				"error", err,
			)
		}
	}

	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handlePushDeploymentTarget(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var webhookURL string
	var updated apiclient.DeploymentTarget

	s.mu.Lock()
	found := false
	for i := range s.data.DeploymentTargets {
		if s.data.DeploymentTargets[i].ID == id {
			s.data.DeploymentTargets[i].AdminOrdinal++
			s.data.DeploymentTargets[i].PendingChanges = false
			updated = s.data.DeploymentTargets[i]
			found = true
			webhookURL = s.webhookURLForFootprintLocked(updated.Footprint, id)
			break
		}
	}
	s.mu.Unlock()

	if !found {
		writeError(w, http.StatusNotFound, fmt.Sprintf("Deployment target not found: %s", id))
		return
	}

	s.logger.Info("mock api-server pushed deployment target",
		"target_id", id,
		"admin_ordinal", updated.AdminOrdinal,
		"webhook_url", webhookURL,
	)

	respPayload := map[string]any{
		"message":      "deployment target pushed",
		"adminordinal": updated.AdminOrdinal,
	}

	if webhookURL != "" {
		if err := s.notifyWebhook(r.Context(), webhookURL); err != nil {
			s.logger.Warn("failed to notify deployment manager webhook",
				"webhook_url", webhookURL,
				"error", err,
			)
			respPayload["webhookNotified"] = false
			respPayload["webhookError"] = err.Error()
		} else {
			respPayload["webhookNotified"] = true
		}
	}

	writeJSON(w, http.StatusOK, respPayload)
}

func (s *Server) webhookURLForFootprintLocked(footprintID, targetID string) string {
	for _, fp := range s.data.Footprints {
		if fp.ID == footprintID && fp.APIURL != "" {
			return strings.TrimRight(fp.APIURL, "/") + "/api/v1/webhooks/" + url.PathEscape(targetID)
		}
	}
	return ""
}

func (s *Server) notifyWebhook(ctx context.Context, webhookURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, webhookURL, nil)
	if err != nil {
		return fmt.Errorf("create webhook request: %w", err)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("call webhook: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned status %d", resp.StatusCode)
	}
	return nil
}

func (s *Server) handleListNetworkSites(w http.ResponseWriter, r *http.Request) {
	targetFilter := r.URL.Query().Get("deploymenttarget")
	footprintFilter := r.URL.Query().Get("footprint")

	s.mu.RLock()
	defer s.mu.RUnlock()

	var footprintTargets map[string]struct{}
	if footprintFilter != "" {
		footprintTargets = make(map[string]struct{})
		for _, dt := range s.data.DeploymentTargets {
			if dt.Footprint == footprintFilter {
				footprintTargets[dt.ID] = struct{}{}
			}
		}
	}

	result := make([]apiclient.NetworkSite, 0, len(s.data.NetworkSites))
	for _, site := range s.data.NetworkSites {
		if targetFilter != "" && site.DeploymentTarget != targetFilter {
			continue
		}
		if footprintTargets != nil {
			if _, ok := footprintTargets[site.DeploymentTarget]; !ok {
				continue
			}
		}
		result = append(result, site)
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleReadNetworkSite(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, site := range s.data.NetworkSites {
		if site.ID == id {
			writeJSON(w, http.StatusOK, site)
			return
		}
	}
	writeError(w, http.StatusNotFound, fmt.Sprintf("Network site not found: %s", id))
}

func (s *Server) handleListSiteAccessPoints(w http.ResponseWriter, r *http.Request) {
	siteID := r.PathValue("id")
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]apiclient.NetworkAccessPoint, 0)
	for _, ap := range s.data.NetworkAccessPoints {
		if ap.NetworkSite == siteID {
			result = append(result, ap)
		}
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleListSiteLinks(w http.ResponseWriter, r *http.Request) {
	siteID := r.PathValue("id")
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]apiclient.NetworkLink, 0)
	for _, link := range s.data.NetworkLinks {
		if link.ConnectingSite == siteID {
			result = append(result, link)
		}
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleListAccessPoints(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	writeJSON(w, http.StatusOK, nonNilSlice(s.data.NetworkAccessPoints))
}

func (s *Server) handleReadAccessPoint(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ap := range s.data.NetworkAccessPoints {
		if ap.ID == id {
			writeJSON(w, http.StatusOK, ap)
			return
		}
	}
	writeError(w, http.StatusNotFound, fmt.Sprintf("Network access point not found: %s", id))
}

func (s *Server) handleListLinks(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	writeJSON(w, http.StatusOK, nonNilSlice(s.data.NetworkLinks))
}

func (s *Server) handleReadLink(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, link := range s.data.NetworkLinks {
		if link.ID == id {
			writeJSON(w, http.StatusOK, link)
			return
		}
	}
	writeError(w, http.StatusNotFound, fmt.Sprintf("Network link not found: %s", id))
}

func nonNilSlice[T any](in []T) []T {
	if in == nil {
		return []T{}
	}
	return in
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"message": msg})
}
