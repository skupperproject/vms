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
	"encoding/json"
	"fmt"
)

// DeploymentTarget status values from components/api-server/resources/components/schema/deploymenttarget.yaml.
const (
	StatusNeverConfigured = "never-configured"
	StatusUpdatingRepo    = "updating-repo"
	StatusAwaitingReview  = "awaiting-review"
	StatusSyncingRepo     = "syncing-repo"
	StatusUpToDate        = "up-to-date"
	StatusSyncFailed      = "sync-failed"
)

// IsValidDeploymentTargetStatus reports whether status is a defined DeploymentTarget status value.
func IsValidDeploymentTargetStatus(status string) bool {
	switch status {
	case StatusNeverConfigured,
		StatusUpdatingRepo,
		StatusAwaitingReview,
		StatusSyncingRepo,
		StatusUpToDate,
		StatusSyncFailed:
		return true
	default:
		return false
	}
}

// Footprint mirrors components/api-server/resources/components/schema/footprint.yaml.
type Footprint struct {
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	APIURL string          `json:"apiurl"`
	Config json.RawMessage `json:"config"`
}

// FootprintConfig holds the known fields extracted from Footprint.Config while preserving the raw JSON.
type FootprintConfig struct {
	GitWorkflow string          `json:"gitWorkflow,omitempty"`
	Raw         json.RawMessage `json:"-"`
}

// ParseConfig decodes known fields from Footprint.Config while retaining the raw payload.
func (f Footprint) ParseConfig() (FootprintConfig, error) {
	trimmed := bytes.TrimSpace(f.Config)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return FootprintConfig{}, nil
	}

	var parsed FootprintConfig
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return FootprintConfig{}, fmt.Errorf("decode footprint config: %w", err)
	}
	parsed.Raw = append(json.RawMessage(nil), trimmed...)
	return parsed, nil
}

// DeploymentTarget mirrors components/api-server/resources/components/schema/deploymenttarget.yaml.
type DeploymentTarget struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Footprint      string `json:"footprint"`
	RepositoryPath string `json:"repositorypath"`
	AdminOrdinal   int    `json:"adminordinal"`
	OperOrdinal    int    `json:"operordinal"`
	CurrentOrdinal int    `json:"currentordinal"`
	PendingChanges bool   `json:"pendingchanges"`
	Status         string `json:"status"`
}

// NetworkSite mirrors components/api-server/resources/components/schema/networksite.yaml.
// Version is optional until added to the api-server OpenAPI schema.
type NetworkSite struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Edge             bool   `json:"edge"`
	Network          string `json:"network"`
	Location         string `json:"location"`
	DeploymentTarget string `json:"deploymenttarget"`
	Version          string `json:"version,omitempty"`
}

// NetworkAccessPoint mirrors components/api-server/resources/components/schema/networkaccesspoint.yaml.
type NetworkAccessPoint struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	NetworkSite string `json:"networksite"`
	Kind        string `json:"kind"`
	Hostname    string `json:"hostname,omitempty"`
	Port        string `json:"port,omitempty"`
	BindHost    string `json:"bindhost,omitempty"`
}

// NetworkLink mirrors components/api-server/resources/components/schema/networklink.yaml.
type NetworkLink struct {
	ID             string `json:"id"`
	AccessPoint    string `json:"accesspoint"`
	ConnectingSite string `json:"connectingsite"`
	Cost           int    `json:"cost"`
}

// SiteDesiredState groups a NetworkSite with its access points, outgoing links, and resolved remote access points.
type SiteDesiredState struct {
	Site               NetworkSite
	AccessPoints       []NetworkAccessPoint
	Links              []NetworkLink
	RemoteAccessPoints map[string]NetworkAccessPoint
}

// DesiredState represents the full desired configuration for a single DeploymentTarget.
type DesiredState struct {
	Target DeploymentTarget
	Sites  []SiteDesiredState
}

// DeploymentTargetStatusUpdate carries the Deployment Manager's status update for a DeploymentTarget.
type DeploymentTargetStatusUpdate struct {
	CurrentOrdinal int    `json:"currentordinal"`
	Status         string `json:"status"`
}
