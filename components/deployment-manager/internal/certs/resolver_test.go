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

package certs

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/skupperproject/vms/components/deployment-manager/internal/apiclient"
)

func TestNoopResolver(t *testing.T) {
	resolver := NewNoopResolver(slog.New(slog.NewTextHandler(io.Discard, nil)))
	bundle, err := resolver.Resolve(context.Background(), apiclient.DesiredState{
		Target: apiclient.DeploymentTarget{ID: "target-1"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if bundle.Certificates == nil || len(bundle.Certificates) != 0 {
		t.Errorf("expected empty initialized map, got %v", bundle.Certificates)
	}
}
