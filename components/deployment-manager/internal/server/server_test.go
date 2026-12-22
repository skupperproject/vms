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

package server

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/skupperproject/vms/components/deployment-manager/internal/reconciler"
)

type stubEnqueuer struct {
	ids []string
	err error
}

func (s *stubEnqueuer) Enqueue(targetID string) error {
	if s.err != nil {
		return s.err
	}
	s.ids = append(s.ids, targetID)
	return nil
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestServer_Webhook(t *testing.T) {
	const validID = "22222222-2222-2222-2222-222222222222"

	enq := &stubEnqueuer{}
	srv := New(enq, discardLogger())

	req := httptest.NewRequest(http.MethodPut, "/api/v1/webhooks/"+validID, nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	if len(enq.ids) != 1 || enq.ids[0] != validID {
		t.Errorf("enqueued ids = %v, want [%s]", enq.ids, validID)
	}

	// Invalid UUID returns 400
	badReq := httptest.NewRequest(http.MethodPut, "/api/v1/webhooks/not-a-uuid", nil)
	badRec := httptest.NewRecorder()
	srv.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Errorf("invalid id status = %d, want 400", badRec.Code)
	}

	// Wrong HTTP method returns 405
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/webhooks/"+validID, nil)
	getRec := httptest.NewRecorder()
	srv.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET webhook status = %d, want 405", getRec.Code)
	}

	// Shutting down returns 503
	enq.err = reconciler.ErrShuttingDown
	sdReq := httptest.NewRequest(http.MethodPut, "/api/v1/webhooks/"+validID, nil)
	sdRec := httptest.NewRecorder()
	srv.ServeHTTP(sdRec, sdReq)
	if sdRec.Code != http.StatusServiceUnavailable {
		t.Errorf("shutdown status = %d, want 503", sdRec.Code)
	}
}

func TestServer_HealthAndReady(t *testing.T) {
	srv := New(&stubEnqueuer{}, discardLogger())

	healthRec := httptest.NewRecorder()
	srv.ServeHTTP(healthRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if healthRec.Code != http.StatusOK {
		t.Errorf("/healthz status = %d, want 200", healthRec.Code)
	}

	notReadyRec := httptest.NewRecorder()
	srv.ServeHTTP(notReadyRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if notReadyRec.Code != http.StatusServiceUnavailable {
		t.Errorf("/readyz before ready status = %d, want 503", notReadyRec.Code)
	}

	srv.SetReady(true)
	readyRec := httptest.NewRecorder()
	srv.ServeHTTP(readyRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if readyRec.Code != http.StatusOK {
		t.Errorf("/readyz after ready status = %d, want 200", readyRec.Code)
	}
}
