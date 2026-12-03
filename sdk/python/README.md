# OpenAgent Command Center Python SDK

Zero-runtime-dependency Python client for the governed A2A and MCP interfaces.
Supports Python 3.9 or later and is distributed locally as a pure-Python wheel.
This is a development SDK; the package is not published to PyPI.

```python
import os

from openagent_command_center import CommandCenterClient

client = CommandCenterClient(
    "https://host.example/api/command-center", os.environ["CC_TOKEN"]
)
card = client.agent_card()
```

The client requires an existing, authorized workspace token and grants no
additional permissions. For packaging acceptance, run
`python tests/package_test.py -v` from this directory with the declared
setuptools build backend already installed. The test builds the wheel without
a package index, installs it in a temporary virtual environment and verifies
the actual imported distribution using synthetic read-only API data.

License: Apache-2.0. The wheel includes the full `LICENSE` and `NOTICE` from
the repository; those checked-in package copies must stay in sync with the root.
