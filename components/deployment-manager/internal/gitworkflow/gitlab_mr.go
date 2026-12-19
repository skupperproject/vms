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

package gitworkflow

import (
	"context"
	"log/slog"

	"github.com/skupperproject/vms/components/deployment-manager/internal/apiclient"
	"github.com/skupperproject/vms/components/deployment-manager/internal/diff"
)

// GitLabMergeRequestWorkflow is a Phase 1 placeholder for the GitLab merge request workflow.
type GitLabMergeRequestWorkflow struct {
	logger *slog.Logger
}

func NewGitLabMergeRequestWorkflow(logger *slog.Logger) *GitLabMergeRequestWorkflow {
	if logger == nil {
		logger = slog.Default()
	}
	return &GitLabMergeRequestWorkflow{logger: logger}
}

func (w *GitLabMergeRequestWorkflow) Name() string {
	return TypeGitLabMergeRequest
}

func (w *GitLabMergeRequestWorkflow) GetCurrentState(_ context.Context, target apiclient.DeploymentTarget) (map[string][]byte, error) {
	w.logger.Debug("reading current git state (stub)",
		"workflow", w.Name(),
		"target_id", target.ID,
		"repository_path", target.RepositoryPath,
	)
	return map[string][]byte{}, nil
}

func (w *GitLabMergeRequestWorkflow) Apply(_ context.Context, target apiclient.DeploymentTarget, changes diff.ChangeSet) (Result, error) {
	logStubApply(w.logger, w.Name(), target, changes, apiclient.StatusAwaitingReview)
	return Result{NextStatus: apiclient.StatusAwaitingReview}, nil
}

func (w *GitLabMergeRequestWorkflow) CheckReviewStatus(_ context.Context, target apiclient.DeploymentTarget) (ReviewState, error) {
	w.logger.Debug("checking merge request status (stub)",
		"workflow", w.Name(),
		"target_id", target.ID,
		"current_ordinal", target.CurrentOrdinal,
	)
	return ReviewStateOpen, nil
}
