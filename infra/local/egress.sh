#!/usr/bin/env bash
# Build the egress proxy image, load it into kind, and (re)deploy it with its secrets.
# Run by up.sh; safe to rerun on a live cluster after changing proxy/.
set -euo pipefail
cd "$(dirname "$0")/../.."
CLUSTER=cubicle
CACHE=.cache
export KUBECONFIG=${KUBECONFIG:-$PWD/$CACHE/kubeconfig}
B=$CACHE/egress-build
mkdir -p "$B"

(cd proxy && CGO_ENABLED=0 go build -trimpath -ldflags=-s -o "../$B/egress" .)
cp proxy/Dockerfile /etc/ssl/certs/ca-certificates.crt "$B/"
docker build -q -t cubicle-egress:dev "$B" >/dev/null
kind load docker-image cubicle-egress:dev --name "$CLUSTER" >/dev/null

# Admin token (control API <-> proxy), kept in .cache only.
[ -s $CACHE/egress-token ] || (umask 077; head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n' > $CACHE/egress-token)
# Test fixture TLS: a throwaway CA and a cert for the in-cluster echo server.
T=$CACHE/test-ca
if [ ! -s $T/echo.crt ]; then
  mkdir -p $T
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 365 -subj /CN=cubicle-test-ca \
    -keyout $T/ca.key -out $T/ca.crt 2>/dev/null
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj /CN=echo.cubicle-test.svc.cluster.local \
    -keyout $T/echo.key -out $T/echo.csr 2>/dev/null
  printf 'subjectAltName=DNS:echo.cubicle-test.svc.cluster.local\n' > $T/ext
  openssl x509 -req -in $T/echo.csr -CA $T/ca.crt -CAkey $T/ca.key -CAcreateserial -days 365 \
    -extfile $T/ext -out $T/echo.crt 2>/dev/null
fi

# Interception CA: the proxy signs leaf certs with it, only for hosts that have a secret
# grant. Sandboxes trust it through a bundle (public roots + this CA) in a ConfigMap.
CA=$CACHE/egress-ca
if [ ! -s $CA/ca.crt ]; then
  mkdir -p $CA && chmod 700 $CA
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 365 -subj "/CN=Cubicle egress CA (local)" \
    -addext basicConstraints=critical,CA:TRUE -addext keyUsage=critical,keyCertSign \
    -keyout $CA/ca.key -out $CA/ca.crt 2>/dev/null
fi
cat /etc/ssl/certs/ca-certificates.crt $CA/ca.crt > $CA/ca-bundle.pem
# Test secret for the e2e suite. Stands in for AWS Secrets Manager in the local loop.
[ -s $CACHE/test-secret ] || (umask 077; printf 'tok_%s' "$(head -c 18 /dev/urandom | od -An -tx1 | tr -d ' \n')" > $CACHE/test-secret)

kubectl apply -f infra/local/egress.yaml >/dev/null
kubectl -n cubicle-system create secret tls egress-ca --cert=$CA/ca.crt --key=$CA/ca.key \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n cubicle-system create secret generic egress-secrets --from-file=TEST_TOKEN=$CACHE/test-secret \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n cubicle-system create secret generic test-roots --from-file=ca.crt=$T/ca.crt \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n cubicle-sandboxes create configmap cubicle-ca --from-file=ca-bundle.pem=$CA/ca-bundle.pem \
  --from-file=cubicle-ca.pem=$CA/ca.crt --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n cubicle-system create secret generic egress-admin --from-file=token=$CACHE/egress-token \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n cubicle-test create secret tls echo-tls --cert=$T/echo.crt --key=$T/echo.key \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n cubicle-system rollout restart deploy/egress >/dev/null
kubectl -n cubicle-test rollout restart deploy/echo >/dev/null
kubectl -n cubicle-system rollout status deploy/egress --timeout=180s >/dev/null
kubectl -n cubicle-test rollout status deploy/echo --timeout=180s >/dev/null
echo "egress: proxy at 10.96.0.100:3128, admin at http://$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $CLUSTER-control-plane):30090"
