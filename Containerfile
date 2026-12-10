# syntax=docker/dockerfile:1.4

##
## Licensed to the Apache Software Foundation (ASF) under one
## or more contributor license agreements.  See the NOTICE file
## distributed with this work for additional information
## regarding copyright ownership.  The ASF licenses this file
## to you under the Apache License, Version 2.0 (the
## "License"); you may not use this file except in compliance
## with the License.  You may obtain a copy of the License at
##
##   http://www.apache.org/licenses/LICENSE-2.0
##
## Unless required by applicable law or agreed to in writing,
## software distributed under the License is distributed on an
## "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
## KIND, either express or implied.  See the License for the
## specific language governing permissions and limitations
## under the License.
##

ARG CONSOLE_VERSION=development
ARG GO_IMAGE_BASE_TAG=1.26

# Stage 1: Base image with package manager
FROM registry.access.redhat.com/ubi10/ubi-minimal:latest AS base

RUN microdnf -y install nodejs tar gzip && \
    microdnf clean all && \
    npm install -g corepack && \
    corepack enable && \
    corepack prepare pnpm@11.18.0 --activate

# Set working directory for the monorepo
WORKDIR /monorepo

# Stage 2: Install all dependencies
FROM base AS dependencies

ARG CONSOLE_VERSION

# Copy workspace configuration first
# These files change less frequently than source code
COPY pnpm-workspace.yaml ./
COPY package.json pnpm-lock.yaml ./

# Copy all package.json files from modules and components
# We only need the manifests, not the source code
COPY modules/package.json ./modules/
COPY components/management-controller/package.json ./components/management-controller/
COPY components/site-controller/package.json ./components/site-controller/
COPY components/api-server/package.json ./components/api-server/
COPY components/console/package.json ./components/console/

# Install all dependencies with build cache
# --frozen-lockfile ensures reproducible builds
RUN --mount=type=cache,id=pnpm,target=/root/.local/share/pnpm/store \
    pnpm install --frozen-lockfile

# Download and install the skupper-console from a released tarball
RUN curl -L -o /tmp/console-embed.tgz --progress-bar \
    "https://github.com/skupperproject/skupper-console/releases/download/${CONSOLE_VERSION}/console-embed.tgz" && \
    mkdir skupper-console && \
    tar -xzf /tmp/console-embed.tgz -C skupper-console/ && rm /tmp/console-embed.tgz

# Stage 3: Build shared packages
FROM dependencies AS shared-builder

# Copy source code for shared packages only
COPY modules/ ./modules/

FROM shared-builder AS management-controller-deploy

COPY components/management-controller/ ./components/management-controller/
COPY components/console/ ./components/console/

# Vite bundle (workspace package `vms-console` in ./components/console); run before deploy so devDependencies stay linked
RUN mkdir -p /deployed && pnpm --filter vms-console build && cp -r ./components/console/dist /deployed/console

# Deploy creates a standalone directory with all dependencies
RUN pnpm --filter "@vms/management-controller" deploy --legacy --prod /deployed/management-controller

# Production image - management-controller
FROM registry.access.redhat.com/ubi10/ubi-minimal:latest AS vms-management-controller

RUN microdnf -y install nodejs shadow-utils && \
    microdnf clean all

WORKDIR /app

# Copy the entire deployed package
COPY --from=management-controller-deploy /deployed/management-controller ./
# Copy console as sibling to /app (code expects ../console/dist)
COPY --from=management-controller-deploy /deployed/console ./console/dist
# Copy skupper-console to /app
COPY --from=dependencies /monorepo/skupper-console ./skupper-console

RUN useradd --uid 10000 runner
USER 10000

EXPOSE 8085
CMD ["node", "index.js"]

FROM shared-builder AS site-controller-deploy

COPY components/site-controller/ ./components/site-controller/

# Deploy creates a standalone directory with all dependencies
RUN pnpm --filter "@vms/site-controller" deploy --legacy --prod /deployed/site-controller

# Production image - site-controller
FROM registry.access.redhat.com/ubi10/ubi-minimal:latest AS vms-site-controller

RUN microdnf -y install nodejs shadow-utils jq && \
    microdnf clean all

WORKDIR /app

# Copy the entire deployed package
COPY --from=site-controller-deploy /deployed/site-controller ./

# Copy scripts to /usr/local/bin so they can be run as commands
COPY --from=site-controller-deploy /monorepo/components/site-controller/scripts/ /usr/local/bin/
RUN chmod +x /usr/local/bin/*

RUN useradd --uid 10000 runner
USER 10000

EXPOSE 8085
CMD ["node", "index.js"]

FROM shared-builder AS api-server-deploy

COPY components/api-server/ ./components/api-server/

# api-spec.yaml is gitignored and @redocly/cli is a devDependency, so bundle before prod deploy
RUN pnpm --filter "@vms/api-server" bundle:api && \
    pnpm --filter "@vms/api-server" deploy --legacy --prod /deployed/api-server && \
    cp ./components/api-server/api-spec.yaml /deployed/api-server/api-spec.yaml

# Production image - api-server
FROM registry.access.redhat.com/ubi10/ubi-minimal:latest AS vms-api-server

RUN microdnf -y install nodejs shadow-utils && \
    microdnf clean all

WORKDIR /app

# Copy the entire deployed package
COPY --from=api-server-deploy /deployed/api-server ./

RUN useradd --uid 10000 runner
USER 10000

EXPOSE 8085
CMD ["node", "index.js"]

# Stage: Build Go deployment-manager binary (follows skupperproject/skupper Dockerfile.controller)
FROM --platform=$BUILDPLATFORM golang:${GO_IMAGE_BASE_TAG} AS deployment-manager-builder

ARG TARGETARCH

WORKDIR /go/src/app

COPY components/deployment-manager/go.mod components/deployment-manager/go.sum* ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY components/deployment-manager/ ./

ENV CGO_ENABLED=0
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=linux GOARCH=${TARGETARCH} go build -o /out/deployment-manager ./cmd/deployment-manager

# Production image - deployment-manager
FROM scratch AS vms-deployment-manager
LABEL \
    org.opencontainers.image.title="Skupper VMS Deployment Manager" \
    org.opencontainers.image.description="Bridges Skupper VMS api-server state to target Git repositories"

WORKDIR /app

COPY --from=deployment-manager-builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=deployment-manager-builder /out/deployment-manager /app/deployment-manager

USER 10000

EXPOSE 8085
CMD ["/app/deployment-manager"]
