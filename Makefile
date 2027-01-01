# Every module listed in go.work (contracts, packages and services).
MODULES := $(shell go list -m -f '{{.Dir}}/...')
BIN     := $(CURDIR)/bin
export PATH := $(BIN):$(PATH)

BUF_VERSION          := v1.75.0
PROTOC_GEN_GO        := v1.36.12
PROTOC_GEN_GO_GRPC   := v1.6.2

.PHONY: help seed totp certs rotate-certs k8s-validate tf-validate infra-tools up up-obs demo web web-test web-e2e web-demo mobile mobile-test mobile-e2e down test test-unit e2e e2e-banking e2e-money cover lint fmt tidy generate tools run-%

help: ## List available targets
	@grep -E '^[a-z%-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-12s %s\n", $$1, $$2}'

certs: ## Generate the development CA and mTLS certificates (infrastructure/certs)
	go run ./packages/go-platform/cmd/devcerts -out infrastructure/certs

rotate-certs: ## Reissue every workload certificate (running services reload them, no restart)
	go run ./packages/go-platform/cmd/devcerts -out infrastructure/certs -reissue

infrastructure/certs/ca.pem:
	$(MAKE) certs

up: infrastructure/certs/ca.pem ## Build services one at a time and start the local stack
	@set -e; for service in $$(docker compose config --services); do \
		docker compose build "$$service"; \
	done
	docker compose up -d --wait

up-fast: infrastructure/certs/ca.pem ## Build and start the stack with Docker's parallel build (large machines)
	docker compose up -d --build --wait

up-obs: infrastructure/certs/ca.pem ## Build and start the stack plus Grafana (http://127.0.0.1:3000)
	@set -e; for service in $$(docker compose --profile observability config --services); do \
		docker compose --profile observability build "$$service"; \
	done
	docker compose --profile observability up -d --wait

web: ## Run the web app in dev mode on http://localhost:5173 (needs `make up`)
	cd apps/web && npm install && npm run dev

web-test: ## Lint, typecheck, unit-test and build the web app
	cd apps/web && npm run lint && npm run typecheck && npm test && npm run build

web-e2e: ## Browser tests (Playwright) against the web image on :8081 (needs `make up`)
	cd apps/web && BASE_URL=http://127.0.0.1:$${WEB_PORT:-8081} npx playwright test

web-demo: ## Build the online demo (fake data, no backend) and test it in a browser
	cd apps/web && npm run e2e:demo

mobile: ## Run the mobile app (Expo); open it with Expo Go on a phone on the same Wi-Fi (needs `make up`)
	cd apps/mobile && npm install && npx expo start

mobile-test: ## Run mobile unit tests, lint, typecheck and Expo diagnostics
	cd apps/mobile && npm test -- --runInBand && npm run lint && npm run typecheck && npx expo-doctor

mobile-e2e: ## Browser tests of the mobile app's web build on a phone viewport (needs `make up`)
	cd apps/mobile && EXPO_PUBLIC_API_URL=http://localhost:8000 npx expo export --platform web && npx playwright test

seed: ## Create demo customers with data in every feature (needs `make up` and jq; safe to rerun)
	./scripts/seed.sh

totp: ## Current TOTP codes of the development analysts (back office login)
	@python3 scripts/totp.py

demo: ## Walk through the public API with curl (needs `make up` and jq)
	./scripts/demo.sh

down: ## Stop the local stack
	docker compose --profile observability down

test: ## Run all tests, including integration tests (needs `make up`)
	PGTEST_REQUIRED=1 go test -race -count=1 $(MODULES)

test-unit: ## Run tests; integration tests are skipped when Postgres is down
	go test -race $(MODULES)

# Host-side gRPC clients (e2e tests, grpcurl) use the dev-client identity.
DEV_CLIENT_TLS := TLS_CA=$(CURDIR)/infrastructure/certs/ca.pem \
	TLS_CERT=$(CURDIR)/infrastructure/certs/dev-client.pem \
	TLS_KEY=$(CURDIR)/infrastructure/certs/dev-client-key.pem

check-alerts: ## Lint and unit-test the Prometheus alert rules (needs docker; same image as `make up`)
	docker run --rm --entrypoint promtool -v $(CURDIR)/infrastructure/monitoring/prometheus:/p:ro prom/prometheus:v3.15.1@sha256:fa3302279710be2f21a8301ec17a8b4f2301fd829bd113839b3b6b02b6f191a2 check rules /p/alerts.yml
	docker run --rm --entrypoint promtool -v $(CURDIR)/infrastructure/monitoring/prometheus:/p:ro prom/prometheus:v3.15.1@sha256:fa3302279710be2f21a8301ec17a8b4f2301fd829bd113839b3b6b02b6f191a2 test rules /p/alerts.test.yml

e2e: ## Run end-to-end tests against the running stack (`make up` first)
	$(DEV_CLIENT_TLS) go test -tags e2e -count=1 -v ./tests/e2e/...

e2e-banking: ## Verify dynamic Pix banking journeys through REST, with the race detector (needs the stack)
	go test -race -tags e2e -run '^TestDynamicQRBanking' -count=1 -v ./tests/e2e/...

e2e-money: ## Money flow end to end (sign-up to ledger, idempotency, concurrency); starts and removes its own stack if none runs
	./scripts/e2e-money.sh

cover: ## Print coverage per package
	go test -cover $(MODULES)

lint: ## Check formatting, run go vet and buf lint
	@test -z "$$(gofmt -l .)" || { gofmt -l .; echo "run 'make fmt'"; exit 1; }
	go vet $(MODULES)
	@if command -v buf >/dev/null; then cd contracts && buf lint; fi

fmt: ## Format all Go code
	gofmt -w .

tidy: ## Run go mod tidy in every module
	@for d in $$(go list -m -f '{{.Dir}}'); do (cd $$d && GOWORK=off go mod tidy); done

k8s-validate: ## Lint and render the Helm chart, validate it against Kubernetes schemas
	helm lint infrastructure/kubernetes/digital-bank
	helm template db infrastructure/kubernetes/digital-bank --namespace bank \
		| kubeconform -strict -summary -kubernetes-version 1.33.0 -skip Certificate

tf-validate: ## terraform fmt + validate (no backend, no AWS credentials needed)
	cd infrastructure/terraform && terraform fmt -recursive -check && \
		terraform init -backend=false -input=false >/dev/null && terraform validate

tools: ## Install buf and the protoc plugins into ./bin
	GOBIN=$(BIN) go install github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION)
	GOBIN=$(BIN) go install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO)
	GOBIN=$(BIN) go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GO_GRPC)

infra-tools: ## Install helm and kubeconform into ./bin
	GOBIN=$(BIN) go install helm.sh/helm/v3/cmd/helm@v3.22.1
	GOBIN=$(BIN) go install github.com/yannh/kubeconform/cmd/kubeconform@v0.8.0

generate: ## Regenerate Go code from contracts/proto
	cd contracts && rm -rf gen && buf lint && buf generate

run-%: ## Run a service locally, e.g. `make run-ledger`
	go run ./services/$*-service/cmd/server
