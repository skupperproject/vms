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
	"bytes"
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"sort"
	"strings"
	"text/template"

	"github.com/skupperproject/vms/components/deployment-manager/internal/apiclient"
	"github.com/skupperproject/vms/components/deployment-manager/internal/certs"
)

const DefaultVersion = "default"

//go:embed files/*/*.tmpl
var embeddedTemplates embed.FS

// Renderer produces relative repository file paths and contents from desired state.
type Renderer interface {
	Render(ctx context.Context, state apiclient.DesiredState, certBundle certs.Bundle) (map[string][]byte, error)
}

type siteTemplateData struct {
	Version            string
	Target             apiclient.DeploymentTarget
	Site               apiclient.NetworkSite
	AccessPoints       []apiclient.NetworkAccessPoint
	Links              []apiclient.NetworkLink
	RemoteAccessPoints map[string]apiclient.NetworkAccessPoint
	Certs              certs.Bundle
}

type parsedTemplate struct {
	outputName string
	tmpl       *template.Template
}

// VersionedRenderer renders Go text/template sets selected by NetworkSite.Version.
type VersionedRenderer struct {
	versions map[string][]parsedTemplate
	logger   *slog.Logger
}

// NewEmbeddedRenderer loads all embedded versioned templates under files/<version>/*.tmpl.
func NewEmbeddedRenderer(logger *slog.Logger) (*VersionedRenderer, error) {
	return NewRendererFromFS(embeddedTemplates, "files", logger)
}

// NewRendererFromFS loads versioned template directories from root inside fsys.
func NewRendererFromFS(fsys fs.FS, root string, logger *slog.Logger) (*VersionedRenderer, error) {
	if logger == nil {
		logger = slog.Default()
	}

	entries, err := fs.ReadDir(fsys, root)
	if err != nil {
		return nil, fmt.Errorf("read template root %q: %w", root, err)
	}

	versions := make(map[string][]parsedTemplate)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		version := entry.Name()
		versionDir := path.Join(root, version)
		files, err := fs.ReadDir(fsys, versionDir)
		if err != nil {
			return nil, fmt.Errorf("read template version directory %q: %w", versionDir, err)
		}

		parsedList := make([]parsedTemplate, 0, len(files))
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".tmpl") {
				continue
			}
			fullPath := path.Join(versionDir, f.Name())
			raw, err := fs.ReadFile(fsys, fullPath)
			if err != nil {
				return nil, fmt.Errorf("read template %q: %w", fullPath, err)
			}
			tmpl, err := template.New(f.Name()).Option("missingkey=error").Parse(string(raw))
			if err != nil {
				return nil, fmt.Errorf("parse template %q: %w", fullPath, err)
			}
			parsedList = append(parsedList, parsedTemplate{
				outputName: strings.TrimSuffix(f.Name(), ".tmpl"),
				tmpl:       tmpl,
			})
		}
		sort.Slice(parsedList, func(i, j int) bool {
			return parsedList[i].outputName < parsedList[j].outputName
		})
		versions[version] = parsedList
	}

	return &VersionedRenderer{
		versions: versions,
		logger:   logger,
	}, nil
}

// Render renders all templates for each NetworkSite in state using its version (or DefaultVersion).
func (r *VersionedRenderer) Render(ctx context.Context, state apiclient.DesiredState, certBundle certs.Bundle) (map[string][]byte, error) {
	rendered := make(map[string][]byte)

	for _, siteState := range state.Sites {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		version := strings.TrimSpace(siteState.Site.Version)
		if version == "" {
			version = DefaultVersion
		}

		tmplSet, ok := r.versions[version]
		if !ok {
			return nil, fmt.Errorf("unsupported network site template version %q for site %q", version, siteState.Site.Name)
		}

		data := siteTemplateData{
			Version:            version,
			Target:             state.Target,
			Site:               siteState.Site,
			AccessPoints:       siteState.AccessPoints,
			Links:              siteState.Links,
			RemoteAccessPoints: siteState.RemoteAccessPoints,
			Certs:              certBundle,
		}

		siteDir := siteState.Site.Name
		if siteDir == "" {
			siteDir = siteState.Site.ID
		}

		for _, pt := range tmplSet {
			var buf bytes.Buffer
			if err := pt.tmpl.Execute(&buf, data); err != nil {
				return nil, fmt.Errorf("render template %q for site %q (version %q): %w", pt.outputName, siteState.Site.Name, version, err)
			}
			relPath := path.Join(siteDir, pt.outputName)
			rendered[relPath] = buf.Bytes()
		}
	}

	r.logger.Debug("rendered templates for deployment target",
		"target_id", state.Target.ID,
		"sites", len(state.Sites),
		"files", len(rendered),
	)

	return rendered, nil
}
