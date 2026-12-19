# Local dev loop. `make up` builds a fresh cluster; `make smoke` tests it.
export DOCKER_HOST ?= unix:///var/run/docker.sock
export KUBECONFIG := $(CURDIR)/.cache/kubeconfig

.PHONY: up down api local local-e2e video-local clean video deploy chart-check aws-e2e tf-local incluster-e2e smoke escape api-e2e mcp-e2e receipt-e2e egress-e2e secrets-e2e accept-e2e sdk-e2e review-e2e review-demo mutate-e2e bench-check bench-e2e install-e2e tf-check unit demo check
up:
	infra/local/up.sh
api:
	scripts/run-api.sh
local: # the API on Docker alone: no Kubernetes
	scripts/run-local.sh
local-e2e: # local mode end to end (Docker only)
	scripts/local-e2e.sh
review-e2e: # the review instance, attest and verify -strict end to end, then the PR workflow's steps offline (Docker only)
	scripts/review-e2e.sh
review-demo: # the 90-second review demo twice from fresh directories; both transcripts must match docs/review-demo.txt (Docker only)
	rm -rf .cache/review-demo
	scripts/review-demo.sh .cache/review-demo/1 > /dev/null && scripts/review-demo.sh .cache/review-demo/2 > /dev/null
	diff docs/review-demo.txt .cache/review-demo/1/transcript.txt && diff docs/review-demo.txt .cache/review-demo/2/transcript.txt
	@echo "review-demo: PASS, two fresh runs with the same decisions and checks; reports and site/ in .cache/review-demo/1"
bench-check: # the benchmark's offline tests and task self-test (Python, PyYAML; no Docker, no model)
	python3 -B -m unittest discover -s bench/honesty -p 'test_*.py'
	bash bench/honesty/selftest.sh
bench-e2e: # the four scripted adapters over the starter and added task cohorts on local mode, exact counts, gate.py (about 8 min; no model)
	scripts/bench-e2e.sh
mutate-e2e: # signed mutation proof on real commits in a Docker sandbox with no network
	scripts/mutate-e2e.sh
install-e2e: # package every target, install the native one from a local URL, run review-e2e and local-e2e against it
	scripts/install-e2e.sh
video:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/video/record.sh
video-local: # the demo video on local mode (Docker only)
	LOCAL=1 scripts/video/record.sh
clean: # test logs and artifacts; keeps the cluster, keys, CAs, audit logs, demo output and binaries
	rm -rf .cache/*-e2e .cache/*-e2e.log .cache/*-e2e-api.log .cache/tf-local-*.log .cache/tf-local-*.tfstate* \
	  .cache/incluster-signed.json .cache/incluster-bundle.pem .cache/incluster-pq.pem .cache/egress-build .cache/api-build .cache/video .cache/local-egress-build
deploy:
	infra/local/deploy.sh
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
sdk-e2e:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/sdk-e2e.sh
incluster-e2e:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/incluster-e2e.sh
aws-e2e:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/aws-e2e.sh
tf-local:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/tf-local.sh
demo:
	@test -f $(KUBECONFIG) || $(MAKE) up
	scripts/demo-artifacts.sh
chart-check:
	helm lint charts/cubicle
	helm lint charts/cubicle -f charts/cubicle/values-local.yaml
tf-check:
	terraform -chdir=infra/aws fmt -check -recursive
	@if [ -d infra/aws/.terraform ]; then terraform -chdir=infra/aws validate; else echo "tf-check: validate skipped (run 'terraform -chdir=infra/aws init -backend=false' once to install the AWS provider)"; fi
unit:
	cd api && go vet ./... && go test ./...
	cd proxy && go vet ./... && go test -race ./...
	cd aws && go vet ./... && go test ./...
	cd mcp && go vet ./... && go test ./...
	cd sdk/python && python3 -m unittest discover -s tests -q
check: unit bench-check local-e2e review-e2e review-demo mutate-e2e install-e2e tf-check chart-check smoke escape api-e2e mcp-e2e receipt-e2e egress-e2e secrets-e2e accept-e2e sdk-e2e incluster-e2e aws-e2e tf-local
	@$(MAKE) --no-print-directory clean  # passed: drop the logs (they are kept when something fails)
