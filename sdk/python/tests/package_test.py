# Copyright 2026 The OpenAgent Authors. All Rights Reserved.
# SPDX-License-Identifier: Apache-2.0

"""Build and install the real SDK wheel without a package index or credentials."""

import email.policy
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import unittest
import zipfile
from email.parser import BytesParser


PACKAGE = pathlib.Path(__file__).resolve().parents[1]
REPOSITORY = PACKAGE.parents[1]
PROJECT_NAME = "openagent-command-center"
MODULE_NAME = "openagent_command_center"

# Isolated, temporary consumer; the transport never opens a network connection.
CONSUMER = """
import importlib.metadata
import json
import pathlib
import sys

import openagent_command_center as sdk
from openagent_command_center import CommandCenterClient, Response, SDK_VERSION

assert sys.prefix != sys.base_prefix, "expected a virtual environment"
assert pathlib.Path(sdk.__file__).resolve().is_relative_to(pathlib.Path(sys.prefix).resolve())
distribution = importlib.metadata.distribution("openagent-command-center")
assert SDK_VERSION == distribution.version
assert not distribution.requires
assert sdk.new_idempotency_key("fixture").startswith("fixture-")

calls = []
def transport(request):
    calls.append(request)
    assert request.method == "GET"
    assert request.url == "https://fixture.invalid/api/command-center/a2a/agent-card"
    return Response(200, {}, json.dumps({
        "protocol": "a2a-draft/1.0", "version": "1.0", "name": "Synthetic",
        "organization_id": "fixture-org", "workspace_id": "fixture-workspace",
        "capabilities": {"mcp": True, "webhooks": False, "async_tasks": True, "human_review_required": True},
        "authentication": {"schemes": ["bearer"], "token_prefix": "ccpat_"},
        "skills": [], "endpoints": {"mcp": "/mcp", "tasks": "/a2a/tasks", "agent_card": "/a2a/agent-card"},
    }).encode("utf-8"))
client = CommandCenterClient("https://fixture.invalid/api/command-center", "ccpat_synthetic_package_fixture", transport=transport)
assert client.agent_card()["workspace_id"] == "fixture-workspace"
assert len(calls) == 1
"""


class WheelPackageTest(unittest.TestCase):
    def run_command(self, args, cwd):
        result = subprocess.run(
            [str(arg) for arg in args], cwd=str(cwd), timeout=90,
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
            encoding="utf-8", errors="replace", check=False,
        )
        self.assertEqual(result.returncode, 0, result.stdout)

    def test_wheel_installs_offline_in_isolated_consumer(self):
        with tempfile.TemporaryDirectory(prefix="cc-python-sdk-package-") as temp_dir:
            temp = pathlib.Path(temp_dir)
            source = temp / "source"
            wheels = temp / "wheels"
            consumer = temp / "consumer"
            wheels.mkdir()
            consumer.mkdir()
            # Build the actual checked-in package configuration, without
            # mutation of the checkout or reliance on stale egg-info files.
            shutil.copytree(PACKAGE, source, ignore=shutil.ignore_patterns(
                "__pycache__", "*.pyc", "*.egg-info", "build", "dist", ".venv", ".pytest_cache",
            ))
            self.run_command([
                sys.executable, "-I", "-m", "pip", "--isolated", "--disable-pip-version-check", "--no-cache-dir",
                "wheel", "--no-index", "--no-deps", "--no-build-isolation", "--wheel-dir", wheels, source,
            ], temp)
            archives = list(wheels.glob("*.whl"))
            self.assertEqual(len(archives), 1)
            wheel = archives[0]
            self.assertTrue(wheel.name.endswith("-py3-none-any.whl"), wheel.name)
            with zipfile.ZipFile(wheel) as archive:
                names = set(archive.namelist())
                dist_info = next(name.rsplit("/", 1)[0] for name in names if name.endswith(".dist-info/METADATA"))
                mandatory = {f"{MODULE_NAME}/__init__.py", f"{dist_info}/METADATA", f"{dist_info}/WHEEL", f"{dist_info}/RECORD"}
                self.assertTrue(mandatory.issubset(names), names)
                self.assertTrue(all(name == f"{MODULE_NAME}/__init__.py" or name.startswith(f"{dist_info}/") for name in names), names)
                metadata = BytesParser(policy=email.policy.default).parsebytes(archive.read(f"{dist_info}/METADATA"))
                self.assertEqual(metadata["Name"], PROJECT_NAME)
                self.assertEqual(metadata["Requires-Python"], ">=3.9")
                self.assertEqual(metadata.get_all("Requires-Dist", []), [])
                self.assertEqual(metadata["Description-Content-Type"], "text/markdown")
                self.assertIn("OpenAgent Command Center Python SDK", metadata.get_payload())
                for legal in ("LICENSE", "NOTICE"):
                    candidates = [name for name in names if name.startswith(f"{dist_info}/") and name.rsplit("/", 1)[-1] == legal]
                    self.assertEqual(len(candidates), 1, f"wheel must include {legal}")
                    self.assertEqual(archive.read(candidates[0]).decode("utf-8").replace("\r\n", "\n"),
                                     (REPOSITORY / legal).read_text(encoding="utf-8"))

            environment = temp / "venv"
            self.run_command([sys.executable, "-I", "-m", "venv", environment], temp)
            interpreter = environment / ("Scripts/python.exe" if os.name == "nt" else "bin/python")
            self.run_command([
                interpreter, "-I", "-m", "pip", "--isolated", "--disable-pip-version-check", "--no-cache-dir",
                "install", "--no-index", "--no-deps", wheel,
            ], consumer)
            self.run_command([interpreter, "-I", "-c", CONSUMER], consumer)


if __name__ == "__main__":
    unittest.main()
