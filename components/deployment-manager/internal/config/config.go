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
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strings"
)

const (
	EnvAPIServerEndpoint = "VMS_API_SERVER_ENDPOINT"
	EnvFootprintID       = "VMS_FOOTPRINT_ID"
	EnvListenAddr        = "VMS_LISTEN_ADDR"
	EnvLogLevel          = "LOG_LEVEL"
	EnvLogFormat         = "LOG_FORMAT"

	DefaultListenAddr = ":8085"
	DefaultLogFormat  = "text"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Config holds runtime configuration for the Deployment Manager.
type Config struct {
	APIServerEndpoint string
	FootprintID       string
	ListenAddr        string
	LogLevel          slog.Level
	LogFormat         string
}

// Load reads and validates configuration from process environment variables.
func Load() (Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LoadFrom reads and validates configuration using the supplied lookup function.
func LoadFrom(lookup func(string) (string, bool)) (Config, error) {
	var errs []error

	endpointRaw, _ := lookup(EnvAPIServerEndpoint)
	endpointRaw = strings.TrimSpace(endpointRaw)
	if endpointRaw == "" {
		errs = append(errs, fmt.Errorf("%s is required", EnvAPIServerEndpoint))
	} else {
		parsed, err := url.Parse(endpointRaw)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			errs = append(errs, fmt.Errorf("%s must be a valid http or https URL", EnvAPIServerEndpoint))
		}
	}

	footprintID, _ := lookup(EnvFootprintID)
	footprintID = strings.TrimSpace(footprintID)
	if footprintID == "" {
		errs = append(errs, fmt.Errorf("%s is required", EnvFootprintID))
	} else if !IsValidUUID(footprintID) {
		errs = append(errs, fmt.Errorf("%s must be a valid UUID", EnvFootprintID))
	}

	listenAddr, ok := lookup(EnvListenAddr)
	listenAddr = strings.TrimSpace(listenAddr)
	if !ok || listenAddr == "" {
		listenAddr = DefaultListenAddr
	}

	logLevel := slog.LevelInfo
	if rawLevel, ok := lookup(EnvLogLevel); ok && strings.TrimSpace(rawLevel) != "" {
		parsedLevel, err := parseLogLevel(rawLevel)
		if err != nil {
			errs = append(errs, err)
		} else {
			logLevel = parsedLevel
		}
	}

	logFormat := DefaultLogFormat
	if rawFormat, ok := lookup(EnvLogFormat); ok && strings.TrimSpace(rawFormat) != "" {
		normalized := strings.ToLower(strings.TrimSpace(rawFormat))
		if normalized != "text" && normalized != "json" {
			errs = append(errs, fmt.Errorf("%s must be 'text' or 'json', got %q", EnvLogFormat, rawFormat))
		} else {
			logFormat = normalized
		}
	}

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}

	return Config{
		APIServerEndpoint: strings.TrimRight(endpointRaw, "/"),
		FootprintID:       footprintID,
		ListenAddr:        listenAddr,
		LogLevel:          logLevel,
		LogFormat:         logFormat,
	}, nil
}

// IsValidUUID reports whether s is a canonical 36-character UUID.
func IsValidUUID(s string) bool {
	return uuidPattern.MatchString(s)
}

// NewLogger creates a structured slog.Logger configured with the given level and format.
func NewLogger(w io.Writer, level slog.Level, format string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: level}
	if strings.EqualFold(format, "json") {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}

func parseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("%s must be one of debug, info, warn, error; got %q", EnvLogLevel, raw)
	}
}
