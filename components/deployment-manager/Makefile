# Licensed to the Apache Software Foundation (ASF) under one
# or more contributor license agreements.  See the NOTICE file
# distributed with this work for additional information
# regarding copyright ownership.  The ASF licenses this file
# to you under the Apache License, Version 2.0 (the
# "License"); you may not use this file except in compliance
# with the License.  You may obtain a copy of the License at
#
#   http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing,
# software distributed under the License is distributed on an
# "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
# KIND, either express or implied.  See the License for the
# specific language governing permissions and limitations
# under the License.

CONTAINER_ENGINE ?= docker
IMAGE_NAME ?= quay.io/skupper/vms-deployment-manager:latest
BIN_DIR := bin

.PHONY: build build-mock-api run-mock-api test vet fmt image clean

build:
	mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -o $(BIN_DIR)/deployment-manager ./cmd/deployment-manager

build-mock-api:
	mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -o $(BIN_DIR)/mock-api-server ./cmd/mock-api-server

run-mock-api:
	go run ./cmd/mock-api-server

test:
	go test -race -v ./...

vet:
	go vet ./...

fmt:
	gofmt -s -w .

image:
	$(CONTAINER_ENGINE) build -f ../../Containerfile --target vms-deployment-manager -t $(IMAGE_NAME) ../..

clean:
	rm -rf $(BIN_DIR) coverage.out
