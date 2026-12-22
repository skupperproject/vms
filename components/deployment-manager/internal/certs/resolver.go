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
	"log/slog"

	"github.com/skupperproject/vms/components/deployment-manager/internal/apiclient"
)

// Bundle holds certificate artifacts resolved for a DeploymentTarget reconciliation.
type Bundle struct {
	Certificates map[string][]byte
}

// Resolver determines the certificates required for a DeploymentTarget's desired state.
type Resolver interface {
	Resolve(ctx context.Context, state apiclient.DesiredState) (Bundle, error)
}

// NoopResolver is the Phase 1 placeholder until certificate resolution is implemented.
type NoopResolver struct {
	logger *slog.Logger
}

func NewNoopResolver(logger *slog.Logger) *NoopResolver {
	if logger == nil {
		logger = slog.Default()
	}
	return &NoopResolver{logger: logger}
}

func (r *NoopResolver) Resolve(_ context.Context, state apiclient.DesiredState) (Bundle, error) {
	r.logger.Debug("certificate resolution placeholder invoked",
		"target_id", state.Target.ID,
		"sites", len(state.Sites),
	)
	return Bundle{Certificates: map[string][]byte{}}, nil
}
