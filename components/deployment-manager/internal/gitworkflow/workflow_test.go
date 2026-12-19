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
	"io"
	"log/slog"
	"testing"

	"github.com/skupperproject/vms/components/deployment-manager/internal/apiclient"
	"github.com/skupperproject/vms/components/deployment-manager/internal/diff"
)

func TestFactory(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	cases := []struct {
		input           string
		wantName        string
		wantStatus      string
		wantReviewCheck bool
	}{
		{input: "", wantName: TypeCommit, wantStatus: apiclient.StatusSyncingRepo, wantReviewCheck: false},
		{input: TypeCommit, wantName: TypeCommit, wantStatus: apiclient.StatusSyncingRepo, wantReviewCheck: false},
		{input: TypeGitHubPullRequest, wantName: TypeGitHubPullRequest, wantStatus: apiclient.StatusAwaitingReview, wantReviewCheck: true},
		{input: TypeGitLabMergeRequest, wantName: TypeGitLabMergeRequest, wantStatus: apiclient.StatusAwaitingReview, wantReviewCheck: true},
	}

	for _, tc := range cases {
		t.Run(tc.wantName+"_"+tc.input, func(t *testing.T) {
			wf, err := New(apiclient.FootprintConfig{GitWorkflow: tc.input}, logger)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if wf.Name() != tc.wantName {
				t.Errorf("Name() = %q, want %q", wf.Name(), tc.wantName)
			}

			target := apiclient.DeploymentTarget{ID: "t1", RepositoryPath: "sites/t1", CurrentOrdinal: 1}
			current, err := wf.GetCurrentState(context.Background(), target)
			if err != nil {
				t.Fatalf("GetCurrentState error: %v", err)
			}
			if len(current) != 0 {
				t.Errorf("expected empty current state, got %v", current)
			}

			res, err := wf.Apply(context.Background(), target, diff.ChangeSet{
				Added: []diff.FileChange{{Path: "site.yaml", Content: []byte("ok")}},
			})
			if err != nil {
				t.Fatalf("Apply error: %v", err)
			}
			if res.NextStatus != tc.wantStatus {
				t.Errorf("NextStatus = %q, want %q", res.NextStatus, tc.wantStatus)
			}

			checker, ok := wf.(ReviewStatusChecker)
			if ok != tc.wantReviewCheck {
				t.Fatalf("implements ReviewStatusChecker = %v, want %v", ok, tc.wantReviewCheck)
			}
			if ok {
				state, err := checker.CheckReviewStatus(context.Background(), target)
				if err != nil {
					t.Fatalf("CheckReviewStatus error: %v", err)
				}
				if state != ReviewStateOpen {
					t.Errorf("CheckReviewStatus() = %q, want %q", state, ReviewStateOpen)
				}
			}
		})
	}

	if _, err := New(apiclient.FootprintConfig{GitWorkflow: "unknown"}, logger); err == nil {
		t.Fatalf("expected error for unsupported workflow")
	}
}
