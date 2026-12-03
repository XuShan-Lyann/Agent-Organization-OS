# OpenAgent Command Center TypeScript SDK

Zero-runtime-dependency ESM client for the governed A2A and MCP interfaces.
Supports Node.js 22.6 or later and includes compiled JavaScript and TypeScript
declarations. This is a development package; registry publication is disabled.

```ts
import {CommandCenterClient} from "@openagent/command-center-sdk";

const client = new CommandCenterClient({
  baseUrl: "https://host.example/api/command-center",
  token: process.env.CC_TOKEN!,
});

const card = await client.agentCard();
```

The client uses an existing, authorized workspace token and does not grant
additional permissions. For local package validation, run `npm run test:package`
from the SDK source directory with TypeScript on PATH. Tests build a tarball,
install it in a temporary offline consumer, and exercise its public imports.

License: Apache-2.0. The distributed `dist/LICENSE` and `dist/NOTICE` contain
the full license and attribution from the project repository.
