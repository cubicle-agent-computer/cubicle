#!/usr/bin/env bash
# The AWS code paths against the local stand-in (moto): audit batches and signed receipts
# shipped to an Object Lock bucket and rebuilt from S3 alone; receipts signed by a KMS
# P-384 key; injected secrets read from Secrets Manager, with rotation picked up live.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
PORT=${PORT:-8793}; URL=http://127.0.0.1:$PORT; T=.cache/aws-e2e
rm -rf $T && mkdir -p $T
export CUBICLE_API_KEY=e2e-$RANDOM$RANDOM CUBICLE_ADDR=127.0.0.1:$PORT CUBICLE_AUDIT_DIR=$T/logs \
  CUBICLE_RECEIPT_KEY=$T/k.pem CUBICLE_RECEIPT_KMS_KEY=alias/cubicle-receipts CUBICLE_AUDIT_BUCKET=cubicle-audit-local
aws_local_env
(cd api && go build -o ../.cache/cubicle-api . && go build -o ../.cache/cubicle-receipt ./cmd/receipt)
egress_env
.cache/cubicle-api >$T/api.log 2>&1 & API_PID=$!
ROT=""
trap 'kill $API_PID 2>/dev/null; [ -n "$ROT" ] && awsl secretsmanager put-secret-value --secret-id cubicle/egress/TEST_TOKEN --secret-string "$(cat .cache/test-secret)" >/dev/null' EXIT
for _ in $(seq 1 50); do curl -sf "$URL/healthz" >/dev/null && break; sleep 0.1; done
c() { curl -s -H "X-API-Key: $CUBICLE_API_KEY" "$@"; }
j() { python3 -c "import json,sys; d=json.load(sys.stdin); print($1)"; }
fail() { echo "FAIL: $*" >&2; exit 1; }
ok() { printf '  %-44s %s\n' "$1" "${2:-}"; }
run() { c -X POST "$URL/sandboxes/$1/exec" -d "$(python3 -c 'import json,sys; print(json.dumps({"cmd": sys.argv[1]}))' "$2")"; }
sha() { printf '%s' "$1" | sha256sum | cut -d' ' -f1; }
E=echo.cubicle-test.svc.cluster.local

echo "aws-e2e (local stand-in: $CUBICLE_AWS_ENDPOINT)"
curl -sf "$URL/healthz" >/dev/null || fail "API didn't start: $(tail -3 $T/api.log)"
k wait sandboxwarmpool/python-pool --for=jsonpath='{.status.readyReplicas}'=3 --timeout=180s >/dev/null || fail "warm pool not ready"

# KMS: the API's ECDSA key is the KMS key; the private half never left KMS.
c "$URL/receipt-key.pem" > $T/bundle.pem
[ "$(openssl pkey -pubin -in $T/bundle.pem -outform DER 2>/dev/null | base64 -w0)" = "$(awsl kms get-public-key --key-id alias/cubicle-receipts --query PublicKey --output text)" ] || fail "ECDSA key is not the KMS key"
[ ! -e $T/k.pem ] || fail "a local ECDSA key was created although KMS is configured"
ok "KMS receipt key" "ECDSA P-384 public key matches KMS; no local private key"

# A session, shipped to S3 as it happens.
ID=$(c -X POST "$URL/sandboxes" -d "{\"secrets\": [{\"name\": \"TEST_TOKEN\", \"host\": \"$E\"}]}" | j 'd["id"]')
run "$ID" 'mkdir -p /tmp/a && printf "import unittest\nclass T(unittest.TestCase):\n  def test(self): pass\n" > /tmp/a/test_a.py && cd /tmp/a && python3 -m unittest -q' >/dev/null
printf 'import json,sys,urllib.request\nr=urllib.request.Request("https://%s/headers")\nr.add_header("Authorization","Bearer "+sys.argv[1])\nprint(json.load(urllib.request.urlopen(r,timeout=8))["authorization_sha256"])\n' "$E" \
  | c -X PUT --data-binary @- "$URL/sandboxes/$ID/files?path=/tmp/get.py" >/dev/null
PH=cubicle-secret-TEST_TOKEN
got=$(run "$ID" "python3 /tmp/get.py $PH" | j 'd["stdout"].strip()')
[ "$got" = "$(sha "Bearer $(cat .cache/test-secret)")" ] || fail "secret from Secrets Manager not injected ($got)"
ok "Secrets Manager" "proxy injected the value stored in Secrets Manager"
ROT=1; NEW=rotated-$RANDOM$RANDOM
awsl secretsmanager put-secret-value --secret-id cubicle/egress/TEST_TOKEN --secret-string "$NEW" >/dev/null
sleep 3 # proxy cache TTL is 2 s locally
got=$(run "$ID" "python3 /tmp/get.py $PH" | j 'd["stdout"].strip()')
[ "$got" = "$(sha "Bearer $NEW")" ] || fail "rotated secret not picked up ($got)"
ok "secret rotation" "new value used within the cache TTL, no restart"
c "$URL/sandboxes/$ID/receipt?format=signed" > $T/signed.json
c -X DELETE "$URL/sandboxes/$ID" >/dev/null
sleep 2

# Rebuild the audit log from S3 alone and check it.
awsl s3api list-objects-v2 --bucket cubicle-audit-local --prefix "audit/$ID/" --query 'Contents[].Key' --output text | tr '\t' '\n' | sort > $T/keys
n=$(wc -l < $T/keys)
: > $T/from-s3.jsonl
while read -r key; do awsl s3 cp "s3://cubicle-audit-local/$key" - >> $T/from-s3.jsonl; done < $T/keys
cmp -s $T/from-s3.jsonl "$CUBICLE_AUDIT_DIR/$ID.jsonl" || fail "log rebuilt from S3 differs from the local log"
set +e; .cache/cubicle-receipt $T/from-s3.jsonl >/dev/null; rc=$?; set -e
[ $rc -ne 3 ] || fail "chain from S3 doesn't verify"
ok "S3 audit log" "$n immutable batch objects; rebuilt log identical, chain verifies"
v=$(awsl s3api list-object-versions --bucket cubicle-audit-local --prefix "$(head -1 $T/keys)" --query 'Versions[0].VersionId' --output text)
awsl s3api delete-object --bucket cubicle-audit-local --key "$(head -1 $T/keys)" --version-id "$v" >/dev/null 2>&1 && fail "Object Lock let a delete through"
ok "Object Lock" "deleting an audit object is refused (compliance mode)"
rk=$(awsl s3api list-objects-v2 --bucket cubicle-audit-local --prefix "receipts/$ID/" --query 'Contents[0].Key' --output text)
awsl s3 cp "s3://cubicle-audit-local/$rk" $T/receipt-from-s3.json >/dev/null
set +e; .cache/cubicle-receipt verify -pub $T/bundle.pem $T/receipt-from-s3.json >/dev/null 2>&1; rc=$?; set -e
[ $rc -ne 3 ] || fail "receipt from S3 doesn't verify (KMS ECDSA + ML-DSA)" # 0/1 = verdict, 3 = bad signature
ok "signed receipt in S3" "verifies: KMS ECDSA + ML-DSA-65"
echo "aws-e2e: ok"
