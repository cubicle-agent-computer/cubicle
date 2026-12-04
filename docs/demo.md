# Demo: Claude Code on a Cubicle sandbox (rough cut for the video)

1. Start the cluster and the API:
   ```bash
   make up
   export CUBICLE_API_KEY=demo-key
   (cd mcp && go build -o ../.cache/cubicle-mcp .)
   go run ./api
   ```
2. In another terminal, from the repo root, add the MCP server to Claude Code:
   ```bash
   claude mcp add cubicle --env CUBICLE_API_KEY=demo-key -- "$PWD/.cache/cubicle-mcp"
   ```
3. Ask Claude Code:
   > Create a Cubicle sandbox. Write a small Python package with a bug and a failing unittest, run the tests, fix the bug, run them again, and summarise what failed and what you changed. Destroy the sandbox at the end.
4. Screen-record it. While the agent is working, run `kubectl -n cubicle-sandboxes get pods` beside it to show the sandbox pod.

**Limit until week 5:** sandboxes have no network at all, so the agent can't `git clone` or `pip install`. Use code written with `write_file` until the egress proxy exists.
