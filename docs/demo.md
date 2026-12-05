# Demo: Claude Code on a Cubicle sandbox (rough cut for the video)

1. Start the cluster (once), then the API. Keep this terminal open:
   ```bash
   make up      # skip if the cluster is already running
   make api     # builds the API and MCP server, wires them to the cluster, serves on 127.0.0.1:8787
   ```
   `make api` sets `KUBECONFIG` to the cluster's own `.cache/kubeconfig`. Don't run the API from a shell without it: kubectl then uses `~/.kube/config` and points at another cluster.
2. In another terminal, from the repo root, add the MCP server to Claude Code:
   ```bash
   claude mcp add cubicle --env CUBICLE_API_KEY=demo-key \
     --env CUBICLE_EGRESS_ALLOW=pypi.org,files.pythonhosted.org -- "$PWD/.cache/cubicle-mcp"
   ```
3. Ask Claude Code:
   > Create a Cubicle sandbox. Write a small Python package with a bug and a failing unittest, pip install pytest, run the tests, fix the bug, run them again, then call get_receipt with your summary as the claim and act on it. Destroy the sandbox at the end.
4. Screen-record it. While the agent is working, show the sandbox pod beside it:
   ```bash
   KUBECONFIG=.cache/kubeconfig kubectl -n cubicle-sandboxes get pods -w
   ```

5. Show the receipt and the Replay page (`/sandboxes/{id}/replay`, linked from the receipt; it needs the API key header, so open it with `curl -H "X-API-Key: demo-key" ... > replay.html`).

The sandbox reaches only the hosts in `CUBICLE_EGRESS_ALLOW`. Anything else is refused, recorded, and makes the receipt FLAGGED, which is worth showing on camera: ask the agent to fetch `https://example.com` too.
