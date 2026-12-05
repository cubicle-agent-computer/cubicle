# SDKs

Both SDKs wrap the control API and have no dependencies. Set `CUBICLE_URL` and `CUBICLE_API_KEY`, or pass them in.

**Python** (`sdk/python`, Python 3.9+, standard library only):
```python
from cubicle import Client
with Client().create(allow=["pypi.org", "files.pythonhosted.org"]) as sbx:
    sbx.exec("pip install requests")
    print(sbx.receipt(claim="done").text)
```

**TypeScript** (`sdk/typescript`, global `fetch`; Node 22.6+ runs the `.ts` source directly):
```ts
import { Client } from "@cubicle/sdk";
const sbx = await new Client().create({ allow: ["registry.npmjs.org"] });
console.log((await sbx.exec("npm -v")).stdout);
await sbx.destroy();
```

Both cover create (allowlist, learn mode, secrets), exec, files, receipt (also signed), accept, policy, revoke and destroy. `make sdk-e2e` runs both against the live API. Neither is published to PyPI or npm yet.
