# Local dev loop. `make up` builds a fresh cluster; `make smoke` tests it.
export DOCKER_HOST ?= unix:///var/run/docker.sock
export KUBECONFIG := $(CURDIR)/.cache/kubeconfig

.PHONY: up down smoke escape check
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
check: smoke escape
