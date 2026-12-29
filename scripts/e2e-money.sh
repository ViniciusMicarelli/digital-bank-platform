#!/usr/bin/env bash
# One command for the whole money-flow end-to-end test (tests/e2e/money_flow_test.go).
#
#   make e2e-money            # same thing
#
# It uses the stack that is already running (`make up`). If the gateway does
# not answer, it starts a private Compose project, runs the test and removes
# the containers, networks and volumes it created. Nothing is mocked.
#
#   KEEP_STACK=1 ./scripts/e2e-money.sh   keep the stack it started
#   E2E_PROJECT=name                      Compose project name for that stack
#   GATEWAY_PORT / WEB_PORT               host ports for that stack (default 8000 / 8081)
#   E2E_COMPOSE_PROJECT=name              project of an already running stack, to also run
#                                         the outage test (freezes ledger-service)
#   GATEWAY_URL=http://127.0.0.1:8000     gateway to test (default: http://127.0.0.1:$GATEWAY_PORT)
set -euo pipefail
cd "$(dirname "$0")/.."

GATEWAY_URL=${GATEWAY_URL:-http://127.0.0.1:${GATEWAY_PORT:-8000}}
PROJECT=${E2E_PROJECT:-digital-bank-e2e-money}
started=0

cleanup() {
  # The outage test freezes ledger-service; never leave it frozen after a
  # timeout or Ctrl-C (also on a stack the user supplied via E2E_COMPOSE_PROJECT).
  if [[ -n ${E2E_COMPOSE_PROJECT:-} ]]; then
    docker compose -p "$E2E_COMPOSE_PROJECT" unpause ledger-service >/dev/null 2>&1 || true
  fi
  if [[ $started == 1 && ${KEEP_STACK:-0} != 1 ]]; then
    echo "▶ removing the stack this run started"
    docker compose -p "$PROJECT" down -v --remove-orphans
  fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM

if ! curl -fsS -o /dev/null "$GATEWAY_URL/healthz" 2>/dev/null; then
  [[ -f infrastructure/certs/ca.pem ]] || make certs
  echo "▶ no stack at $GATEWAY_URL: starting project $PROJECT"
  started=1
  docker compose -p "$PROJECT" up -d --build --wait
  export E2E_COMPOSE_PROJECT=$PROJECT
fi

echo "▶ running the money-flow e2e against $GATEWAY_URL"
TLS_CA=$PWD/infrastructure/certs/ca.pem \
TLS_CERT=$PWD/infrastructure/certs/dev-client.pem \
TLS_KEY=$PWD/infrastructure/certs/dev-client-key.pem \
GATEWAY_URL=$GATEWAY_URL \
  go test -race -tags e2e -run '^TestMoneyFlow' -count=1 -timeout 5m -v ./tests/e2e/...
