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

package config

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func lookupFromMap(m map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := m[key]
		return v, ok
	}
}

func TestLoadFrom_Defaults(t *testing.T) {
	cfg, err := LoadFrom(lookupFromMap(map[string]string{
		EnvAPIServerEndpoint: "http://api-server:8085/",
		EnvFootprintID:       "11111111-1111-1111-1111-111111111111",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.APIServerEndpoint != "http://api-server:8085" {
		t.Errorf("APIServerEndpoint = %q, want trimmed URL", cfg.APIServerEndpoint)
	}
	if cfg.FootprintID != "11111111-1111-1111-1111-111111111111" {
		t.Errorf("FootprintID = %q", cfg.FootprintID)
	}
	if cfg.ListenAddr != DefaultListenAddr {
		t.Errorf("ListenAddr = %q, want %q", cfg.ListenAddr, DefaultListenAddr)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want info", cfg.LogLevel)
	}
	if cfg.LogFormat != DefaultLogFormat {
		t.Errorf("LogFormat = %q, want %q", cfg.LogFormat, DefaultLogFormat)
	}
}

func TestLoadFrom_Overrides(t *testing.T) {
	cfg, err := LoadFrom(lookupFromMap(map[string]string{
		EnvAPIServerEndpoint: "https://vms.example.com:8443",
		EnvFootprintID:       "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE",
		EnvListenAddr:        "127.0.0.1:9090",
		EnvLogLevel:          "DEBUG",
		EnvLogFormat:         "JSON",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:9090" {
		t.Errorf("ListenAddr = %q, want 127.0.0.1:9090", cfg.ListenAddr)
	}
	if cfg.LogLevel != slog.LevelDebug {
		t.Errorf("LogLevel = %v, want debug", cfg.LogLevel)
	}
	if cfg.LogFormat != "json" {
		t.Errorf("LogFormat = %q, want json", cfg.LogFormat)
	}
}

func TestLoadFrom_ValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantSub string
	}{
		{
			name:    "missing required vars",
			env:     map[string]string{},
			wantSub: EnvAPIServerEndpoint,
		},
		{
			name: "invalid url scheme",
			env: map[string]string{
				EnvAPIServerEndpoint: "ftp://api-server:8085",
				EnvFootprintID:       "11111111-1111-1111-1111-111111111111",
			},
			wantSub: "valid http or https URL",
		},
		{
			name: "invalid uuid",
			env: map[string]string{
				EnvAPIServerEndpoint: "http://api-server:8085",
				EnvFootprintID:       "not-a-uuid",
			},
			wantSub: "valid UUID",
		},
		{
			name: "invalid log level",
			env: map[string]string{
				EnvAPIServerEndpoint: "http://api-server:8085",
				EnvFootprintID:       "11111111-1111-1111-1111-111111111111",
				EnvLogLevel:          "verbose",
			},
			wantSub: EnvLogLevel,
		},
		{
			name: "invalid log format",
			env: map[string]string{
				EnvAPIServerEndpoint: "http://api-server:8085",
				EnvFootprintID:       "11111111-1111-1111-1111-111111111111",
				EnvLogFormat:         "xml",
			},
			wantSub: EnvLogFormat,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadFrom(lookupFromMap(tc.env))
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantSub)
			}
		})
	}
}

func TestNewLogger(t *testing.T) {
	var textBuf bytes.Buffer
	NewLogger(&textBuf, slog.LevelDebug, "text").Debug("hello", "k", "v")
	if !strings.Contains(textBuf.String(), "msg=hello") || !strings.Contains(textBuf.String(), "k=v") {
		t.Errorf("unexpected text log output: %s", textBuf.String())
	}

	var jsonBuf bytes.Buffer
	NewLogger(&jsonBuf, slog.LevelInfo, "json").Info("started", "port", 8085)
	if !strings.Contains(jsonBuf.String(), `"msg":"started"`) || !strings.Contains(jsonBuf.String(), `"port":8085`) {
		t.Errorf("unexpected json log output: %s", jsonBuf.String())
	}
}
