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
	"fmt"
	"log/slog"
	"strings"

	"github.com/skupperproject/vms/components/deployment-manager/internal/apiclient"
	"github.com/skupperproject/vms/components/deployment-manager/internal/diff"
)

const (
	TypeCommit             = "commit"
	TypeGitHubPullRequest  = "github-pull-request"
	TypeGitLabMergeRequest = "gitlab-merge-request"
)

// Result describes the outcome of applying a ChangeSet to the target Git repository.
type Result struct {
	NextStatus string
	Reference  string
}

// ReviewState describes the status of a pull/merge request for a DeploymentTarget's currentOrdinal.
type ReviewState string

const (
	ReviewStateOpen     ReviewState = "open"
	ReviewStateMerged   ReviewState = "merged"
	ReviewStateRejected ReviewState = "rejected"
)

// Workflow defines how the Deployment Manager reads and writes manifests in a target Git repository.
type Workflow interface {
	Name() string
	GetCurrentState(ctx context.Context, target apiclient.DeploymentTarget) (map[string][]byte, error)
	Apply(ctx context.Context, target apiclient.DeploymentTarget, changes diff.ChangeSet) (Result, error)
}

// ReviewStatusChecker is implemented by review-gated Git workflows so the Deployment Manager
// can periodically inspect targets in awaiting-review.
type ReviewStatusChecker interface {
	CheckReviewStatus(ctx context.Context, target apiclient.DeploymentTarget) (ReviewState, error)
}

// New constructs the configured Git workflow implementation from FootprintConfig.
func New(cfg apiclient.FootprintConfig, logger *slog.Logger) (Workflow, error) {
	if logger == nil {
		logger = slog.Default()
	}

	workflowType := strings.TrimSpace(cfg.GitWorkflow)
	if workflowType == "" {
		logger.Info("footprint config did not specify gitWorkflow; defaulting to commit",
			"default_workflow", TypeCommit,
		)
		workflowType = TypeCommit
	}

	switch workflowType {
	case TypeCommit:
		return NewCommitWorkflow(logger), nil
	case TypeGitHubPullRequest:
		return NewGitHubPullRequestWorkflow(logger), nil
	case TypeGitLabMergeRequest:
		return NewGitLabMergeRequestWorkflow(logger), nil
	default:
		return nil, fmt.Errorf("unsupported git workflow %q", workflowType)
	}
}

func logStubApply(logger *slog.Logger, workflowName string, target apiclient.DeploymentTarget, changes diff.ChangeSet, nextStatus string) {
	logger.Info("applying change set via stub git workflow",
		"workflow", workflowName,
		"target_id", target.ID,
		"target_name", target.Name,
		"repository_path", target.RepositoryPath,
		"added", len(changes.Added),
		"updated", len(changes.Updated),
		"deleted", len(changes.Deleted),
		"next_status", nextStatus,
	)

	if logger.Enabled(context.Background(), slog.LevelDebug) {
		for _, f := range changes.Added {
			logger.Debug("stub git workflow would add file",
				"workflow", workflowName,
				"path", f.Path,
				"bytes", len(f.Content),
			)
		}
		for _, f := range changes.Updated {
			logger.Debug("stub git workflow would update file",
				"workflow", workflowName,
				"path", f.Path,
				"bytes", len(f.Content),
			)
		}
		for _, p := range changes.Deleted {
			logger.Debug("stub git workflow would delete file",
				"workflow", workflowName,
				"path", p,
			)
		}
	}
}
