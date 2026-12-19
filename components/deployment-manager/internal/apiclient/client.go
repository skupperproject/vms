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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const apiPrefix = "/api/v1alpha1"

// Client defines the api-server operations required by the Deployment Manager.
type Client interface {
	GetFootprint(ctx context.Context, footprintID string) (Footprint, error)
	ListDeploymentTargets(ctx context.Context, footprintID string) ([]DeploymentTarget, error)
	GetDeploymentTarget(ctx context.Context, targetID string) (DeploymentTarget, error)
	FetchDesiredState(ctx context.Context, target DeploymentTarget) (DesiredState, error)
	UpdateDeploymentTargetStatus(ctx context.Context, targetID string, update DeploymentTargetStatusUpdate) error
}

// APIError captures non-2xx responses returned by api-server.
type APIError struct {
	StatusCode int
	Method     string
	Path       string
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("api-server %s %s returned status %d: %s", e.Method, e.Path, e.StatusCode, e.Body)
}

// IsNotFound reports whether err represents an HTTP 404 response from api-server.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// HTTPClient implements Client over HTTP/JSON against the VMS api-server.
type HTTPClient struct {
	baseURL    string
	httpClient *http.Client
	logger     *slog.Logger
}

// NewHTTPClient creates an HTTPClient pointing at baseURL.
func NewHTTPClient(baseURL string, httpClient *http.Client, logger *slog.Logger) *HTTPClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &HTTPClient{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: httpClient,
		logger:     logger,
	}
}

func (c *HTTPClient) GetFootprint(ctx context.Context, footprintID string) (Footprint, error) {
	var fp Footprint
	path := fmt.Sprintf("%s/footprints/%s", apiPrefix, url.PathEscape(footprintID))
	if err := c.getJSON(ctx, path, &fp); err != nil {
		return Footprint{}, fmt.Errorf("get footprint %s: %w", footprintID, err)
	}
	return fp, nil
}

func (c *HTTPClient) ListDeploymentTargets(ctx context.Context, footprintID string) ([]DeploymentTarget, error) {
	var allTargets []DeploymentTarget
	if err := c.getJSON(ctx, apiPrefix+"/deploymenttargets", &allTargets); err != nil {
		return nil, fmt.Errorf("list deployment targets: %w", err)
	}

	matching := make([]DeploymentTarget, 0, len(allTargets))
	for _, dt := range allTargets {
		if dt.Footprint == footprintID {
			matching = append(matching, dt)
		}
	}
	return matching, nil
}

func (c *HTTPClient) GetDeploymentTarget(ctx context.Context, targetID string) (DeploymentTarget, error) {
	var target DeploymentTarget
	path := fmt.Sprintf("%s/deploymenttargets/%s", apiPrefix, url.PathEscape(targetID))
	if err := c.getJSON(ctx, path, &target); err != nil {
		return DeploymentTarget{}, fmt.Errorf("get deployment target %s: %w", targetID, err)
	}
	return target, nil
}

// FetchDesiredState retrieves all NetworkSites, NetworkAccessPoints, and NetworkLinks
// associated with target. Uses existing list endpoints with client-side filtering so it works
// with both the current api-server and mock-api-server until filtered endpoints are added.
func (c *HTTPClient) FetchDesiredState(ctx context.Context, target DeploymentTarget) (DesiredState, error) {
	var allSites []NetworkSite
	if err := c.getJSON(ctx, apiPrefix+"/networksites", &allSites); err != nil {
		return DesiredState{}, fmt.Errorf("list network sites: %w", err)
	}

	matchingSites := make([]NetworkSite, 0)
	for _, site := range allSites {
		if site.DeploymentTarget == target.ID {
			matchingSites = append(matchingSites, site)
		}
	}

	state := DesiredState{
		Target: target,
		Sites:  make([]SiteDesiredState, 0, len(matchingSites)),
	}
	if len(matchingSites) == 0 {
		c.logger.Debug("no network sites associated with deployment target",
			"target_id", target.ID,
			"target_name", target.Name,
		)
		return state, nil
	}

	var allAPs []NetworkAccessPoint
	if err := c.getJSON(ctx, apiPrefix+"/networkaccesspoints", &allAPs); err != nil {
		return DesiredState{}, fmt.Errorf("list network access points: %w", err)
	}

	var allLinks []NetworkLink
	if err := c.getJSON(ctx, apiPrefix+"/networklinks", &allLinks); err != nil {
		return DesiredState{}, fmt.Errorf("list network links: %w", err)
	}

	apsByID := make(map[string]NetworkAccessPoint, len(allAPs))
	apsBySite := make(map[string][]NetworkAccessPoint)
	for _, ap := range allAPs {
		apsByID[ap.ID] = ap
		apsBySite[ap.NetworkSite] = append(apsBySite[ap.NetworkSite], ap)
	}

	linksBySite := make(map[string][]NetworkLink)
	for _, link := range allLinks {
		linksBySite[link.ConnectingSite] = append(linksBySite[link.ConnectingSite], link)
	}

	totalAPs := 0
	totalLinks := 0
	for _, site := range matchingSites {
		siteAPs := apsBySite[site.ID]
		siteLinks := linksBySite[site.ID]
		remoteAPs := make(map[string]NetworkAccessPoint)
		for _, link := range siteLinks {
			if ap, ok := apsByID[link.AccessPoint]; ok {
				remoteAPs[link.AccessPoint] = ap
			}
		}
		totalAPs += len(siteAPs)
		totalLinks += len(siteLinks)
		state.Sites = append(state.Sites, SiteDesiredState{
			Site:               site,
			AccessPoints:       siteAPs,
			Links:              siteLinks,
			RemoteAccessPoints: remoteAPs,
		})
	}

	c.logger.Debug("fetched desired state from api-server",
		"target_id", target.ID,
		"sites", len(state.Sites),
		"access_points", totalAPs,
		"links", totalLinks,
	)

	return state, nil
}

// UpdateDeploymentTargetStatus reports currentordinal and status back to api-server.
// Supported by mock-api-server today and aligned with the planned PUT /deploymenttargets/{id} route.
func (c *HTTPClient) UpdateDeploymentTargetStatus(ctx context.Context, targetID string, update DeploymentTargetStatusUpdate) error {
	path := fmt.Sprintf("%s/deploymenttargets/%s", apiPrefix, url.PathEscape(targetID))
	payload, err := json.Marshal(update)
	if err != nil {
		return fmt.Errorf("marshal status update: %w", err)
	}

	c.logger.Debug("updating deployment target status",
		"target_id", targetID,
		"current_ordinal", update.CurrentOrdinal,
		"status", update.Status,
	)

	if err := c.doJSON(ctx, http.MethodPut, path, bytes.NewReader(payload), nil); err != nil {
		return fmt.Errorf("update deployment target %s status: %w", targetID, err)
	}
	return nil
}

func (c *HTTPClient) getJSON(ctx context.Context, path string, out any) error {
	return c.doJSON(ctx, http.MethodGet, path, nil, out)
}

func (c *HTTPClient) doJSON(ctx context.Context, method, path string, body io.Reader, out any) error {
	reqURL := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, method, reqURL, body)
	if err != nil {
		return fmt.Errorf("build request %s %s: %w", method, path, err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	c.logger.Debug("calling api-server", "method", method, "url", reqURL)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read response %s %s: %w", method, path, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{
			StatusCode: resp.StatusCode,
			Method:     method,
			Path:       path,
			Body:       strings.TrimSpace(string(respBody)),
		}
	}

	if out != nil && len(bytes.TrimSpace(respBody)) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("decode response %s %s: %w", method, path, err)
		}
	}
	return nil
}
