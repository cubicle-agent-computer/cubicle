# Local dev loop. `make up` builds a fresh cluster; `make smoke` tests it.
export DOCKER_HOST ?= unix:///var/run/docker.sock
export KUBECONFIG := $(CURDIR)/.cache/kubeconfig

.PHONY: up down smoke escape api-e2e mcp-e2e check
up:
	infra/local/up.sh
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
check: smoke escape api-e2e mcp-e2e
