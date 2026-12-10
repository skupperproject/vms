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

package templates

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/skupperproject/vms/components/deployment-manager/internal/apiclient"
	"github.com/skupperproject/vms/components/deployment-manager/internal/certs"
)

func TestEmbeddedRenderer_DefaultVersion(t *testing.T) {
	renderer, err := NewEmbeddedRenderer(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewEmbeddedRenderer error: %v", err)
	}

	state := apiclient.DesiredState{
		Target: apiclient.DeploymentTarget{
			ID:           "target-1",
			AdminOrdinal: 2,
		},
		Sites: []apiclient.SiteDesiredState{
			{
				Site: apiclient.NetworkSite{
					ID:               "site-east",
					Name:             "east",
					Edge:             false,
					Network:          "net-1",
					Location:         "loc-1",
					DeploymentTarget: "target-1",
				},
				AccessPoints: []apiclient.NetworkAccessPoint{
					{ID: "ap-1", Name: "east-ap", Kind: "inter-router", Hostname: "east.example", Port: "55671"},
				},
				Links: []apiclient.NetworkLink{
					{ID: "link-1", AccessPoint: "ap-remote", ConnectingSite: "site-east", Cost: 1},
				},
				RemoteAccessPoints: map[string]apiclient.NetworkAccessPoint{
					"ap-remote": {ID: "ap-remote", Hostname: "west.example", Port: "55671"},
				},
			},
		},
	}

	files, err := renderer.Render(context.Background(), state, certs.Bundle{})
	if err != nil {
		t.Fatalf("Render error: %v", err)
	}

	content, ok := files["east/site.yaml"]
	if !ok {
		t.Fatalf("expected east/site.yaml, got keys %v", files)
	}
	text := string(content)
	for _, want := range []string{"name: east", "ordinal: 2", "hostname: east.example", "remoteHost: west.example"} {
		if !strings.Contains(text, want) {
			t.Errorf("rendered file missing %q:\n%s", want, text)
		}
	}
}

func TestEmbeddedRenderer_UnsupportedVersion(t *testing.T) {
	renderer, err := NewEmbeddedRenderer(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewEmbeddedRenderer error: %v", err)
	}

	_, err = renderer.Render(context.Background(), apiclient.DesiredState{
		Sites: []apiclient.SiteDesiredState{
			{Site: apiclient.NetworkSite{ID: "s1", Name: "east", Version: "v999"}},
		},
	}, certs.Bundle{})
	if err == nil {
		t.Fatalf("expected error for unknown version")
	}
}
