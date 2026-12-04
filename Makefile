# Local dev loop. `make up` builds a fresh cluster; `make smoke` tests it.
export DOCKER_HOST ?= unix:///var/run/docker.sock
export KUBECONFIG := $(CURDIR)/.cache/kubeconfig

.PHONY: up down egress smoke escape api-e2e mcp-e2e receipt-e2e egress-e2e secrets-e2e accept-e2e unit demo check
up:
	infra/local/up.sh
egress:
	infra/local/egress.sh
down:
	kind delete cluster --name cubicle
smoke:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/smoke.sh
escape:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/escape.sh
api-e2e:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/api-e2e.sh
mcp-e2e:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/mcp-e2e.sh
receipt-e2e:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/receipt-e2e.sh
egress-e2e:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/egress-e2e.sh
secrets-e2e:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/secrets-e2e.sh
accept-e2e:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/accept-e2e.sh
demo:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/demo-artifacts.sh
unit:
	cd api && go vet ./... && go test ./...
	cd proxy && go vet ./... && go test -race ./...
check: unit smoke escape api-e2e mcp-e2e receipt-e2e egress-e2e secrets-e2e accept-e2e
