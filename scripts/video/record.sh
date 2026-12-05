#!/usr/bin/env bash
# make video: run the demo story against the local cluster and render an MP4.
# Uses its own API binary, port and audit dir, so a `make api` already running is untouched.
set -euo pipefail
cd "$(dirname "$0")/../.."
source scripts/lib.sh
PORT=${PORT:-8794}; OUT=.cache/demo; BIN=.cache/video
mkdir -p $OUT $BIN
export CUBICLE_API_KEY=video-$RANDOM$RANDOM CUBICLE_ADDR=127.0.0.1:$PORT CUBICLE_URL=http://127.0.0.1:$PORT \
  CUBICLE_AUDIT_DIR=$OUT/video-logs CUBICLE_EGRESS_ALLOW=pypi.org,files.pythonhosted.org
(cd api && go build -o ../$BIN/cubicle-api .) && (cd mcp && go build -o ../$BIN/cubicle-mcp .)
egress_env
$BIN/cubicle-api >$OUT/video-api.log 2>&1 & API_PID=$!
trap 'kill $API_PID 2>/dev/null; rm -rf $BIN $OUT/video-logs $OUT/video-api.log' EXIT # keep only the MP4 and transcript
for _ in $(seq 1 50); do curl -sf "$CUBICLE_URL/healthz" >/dev/null && break; sleep 0.1; done
k wait sandboxwarmpool/python-pool --for=jsonpath='{.status.readyReplicas}'=3 --timeout=180s >/dev/null
python3 scripts/video/drive.py $BIN/cubicle-mcp "$CUBICLE_URL" "$CUBICLE_API_KEY" $OUT/video-transcript.json
if [ "${SKIP_RENDER:-}" != 1 ]; then
  python3 scripts/video/render.py $OUT/video-transcript.json $OUT/cubicle-demo.mp4
fi
