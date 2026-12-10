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
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/skupperproject/vms/components/deployment-manager/internal/config"
	"github.com/skupperproject/vms/components/deployment-manager/internal/reconciler"
)

// Enqueuer accepts deployment target IDs for asynchronous reconciliation.
type Enqueuer interface {
	Enqueue(targetID string) error
}

// Server serves the Deployment Manager webhook and health endpoints.
type Server struct {
	enqueuer Enqueuer
	ready    atomic.Bool
	logger   *slog.Logger
	mux      *http.ServeMux
}

// New constructs a webhook HTTP handler.
func New(enqueuer Enqueuer, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		enqueuer: enqueuer,
		logger:   logger,
		mux:      http.NewServeMux(),
	}
	s.mux.HandleFunc("PUT /api/v1/webhooks/{id}", s.handleWebhook)
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /readyz", s.handleReadyz)
	return s
}

// NewHTTPServer creates an http.Server with sensible timeouts for handler.
func NewHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// SetReady marks the server ready or not ready for /readyz probes.
func (s *Server) SetReady(ready bool) {
	s.ready.Store(ready)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	if !config.IsValidUUID(targetID) {
		s.logger.Warn("rejected webhook with invalid deployment target id", "target_id", targetID)
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"message": "invalid deployment target id",
		})
		return
	}

	if err := s.enqueuer.Enqueue(targetID); err != nil {
		if errors.Is(err, reconciler.ErrShuttingDown) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"message": "deployment manager is shutting down",
			})
			return
		}
		s.logger.Error("failed to enqueue deployment target", "target_id", targetID, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to schedule reconciliation",
		})
		return
	}

	s.logger.Info("accepted deployment target webhook", "target_id", targetID)
	writeJSON(w, http.StatusAccepted, map[string]string{
		"status":             "accepted",
		"deploymentTargetId": targetID,
	})
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	if !s.ready.Load() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not-ready"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
