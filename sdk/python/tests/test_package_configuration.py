# Copyright 2026 The OpenAgent Authors. All Rights Reserved.
# SPDX-License-Identifier: Apache-2.0

"""Regression coverage for the independent wheel consumer test plan."""

import pathlib
import subprocess
import sys
import unittest

from package_test import CONSUMER, consumer_targets


class WheelConsumerTargetsTests(unittest.TestCase):
    def test_default_consumer_is_the_build_interpreter(self):
        version = ".".join(map(str, sys.version_info[:2]))
        self.assertEqual(consumer_targets({}), [(sys.executable, version)])

    def test_explicit_consumer_preserves_the_build_interpreter(self):
        alternate = str(pathlib.Path(sys.executable).with_name("fixture-python"))
        version = ".".join(map(str, sys.version_info[:2]))
        self.assertEqual(consumer_targets({
            "CC_SDK_CONSUMER_PYTHON": alternate,
            "CC_SDK_CONSUMER_VERSION": "3.9",
        }), [(sys.executable, version), (alternate, "3.9")])

    def test_incomplete_or_invalid_explicit_consumer_is_rejected(self):
        alternate = str(pathlib.Path(sys.executable).with_name("fixture-python"))
        for environment in (
            {"CC_SDK_CONSUMER_VERSION": "3.9"},
            {"CC_SDK_CONSUMER_PYTHON": alternate},
            {"CC_SDK_CONSUMER_PYTHON": "", "CC_SDK_CONSUMER_VERSION": "3.9"},
            {"CC_SDK_CONSUMER_PYTHON": alternate, "CC_SDK_CONSUMER_VERSION": ""},
            {"CC_SDK_CONSUMER_PYTHON": "python", "CC_SDK_CONSUMER_VERSION": "3.9"},
            {"CC_SDK_CONSUMER_PYTHON": alternate, "CC_SDK_CONSUMER_VERSION": "3.9.25"},
        ):
            with self.subTest(environment=environment):
                with self.assertRaises(ValueError):
                    consumer_targets(environment)

    def test_consumer_rejects_unexpected_python_version_before_sdk_import(self):
        checked = subprocess.run(
            [sys.executable, "-I", "-c", CONSUMER, "0.0"],
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
            encoding="utf-8", errors="replace", timeout=10, check=False,
        )
        self.assertNotEqual(checked.returncode, 0)
        self.assertIn("unexpected consumer Python version", checked.stdout)


if __name__ == "__main__":
    unittest.main()
