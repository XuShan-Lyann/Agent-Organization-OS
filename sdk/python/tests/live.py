# Copyright 2026 The OpenAgent Authors. All Rights Reserved.
# SPDX-License-Identifier: Apache-2.0
"""Live SDK conformance run against an enabled Beego host.

Requires CC_BASE_URL, CC_TOKEN and CC_PROJECT. Not part of unittest discover.
"""

import json
import os
import sys
import uuid
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "sdk" / "python" / "src"))

from openagent_command_center import CommandCenterClient, CommandCenterError  # noqa: E402

FIXTURE = json.loads((ROOT / "sdk" / "conformance" / "fixtures.json").read_text(encoding="utf-8"))
BASE_URL = os.environ.get("CC_BASE_URL")
TOKEN = os.environ.get("CC_TOKEN")
PROJECT = os.environ.get("CC_PROJECT")
RUN_ID = os.environ.get("CC_RUN_ID") or uuid.uuid4().hex[:12]
if not BASE_URL or not TOKEN or not PROJECT:
    raise SystemExit("CC_BASE_URL, CC_TOKEN and CC_PROJECT are required")

client = CommandCenterClient(BASE_URL, TOKEN, timeout=15)
results = []


def step(name, run):
    try:
        detail = run()
        results.append({"name": name, "status": "pass", "detail": detail})
    except Exception as error:
        classified = "%s/%s" % (error.category, error.code) if isinstance(error, CommandCenterError) else str(error)
        results.append({"name": name, "status": "fail", "detail": classified})
        raise


def agent_card():
    card = client.agent_card()
    assert card["protocol"] == FIXTURE["protocol"]
    assert card["version"] == "1.0"
    assert card["workspace_id"]
    return {"protocol": card["protocol"], "workspace_id": card["workspace_id"]}


step("agent-card", agent_card)


def initialize():
    result = client.initialize()
    assert result.get("protocolVersion")
    return {"protocolVersion": result["protocolVersion"]}


step("initialize", initialize)


def list_tools():
    names = {tool["name"] for tool in client.list_tools()}
    for required in FIXTURE["required_tools"]:
        assert required in names, "missing %s" % required
    return {"count": len(names)}


step("tools-list", list_tools)

TASK_ID = "%s%s" % (FIXTURE["task"]["id_prefix"], RUN_ID)


def create_and_read():
    created = client.create_task(
        PROJECT,
        FIXTURE["task"]["title"],
        FIXTURE["task"]["objective"],
        FIXTURE["task"]["acceptance"],
        FIXTURE["task"]["budget"],
        task_id=TASK_ID,
        idempotency_key="sdk-live-task-%s" % RUN_ID,
    )
    assert created["task"]["id"] == TASK_ID
    read = client.get_task(PROJECT, TASK_ID)
    assert read["task"]["id"] == TASK_ID
    assert read["task"]["version"] >= 1
    return {"id": TASK_ID, "state": read["task"]["state"], "version": read["task"]["version"]}


step("a2a-create-and-read", create_and_read)


def message_send():
    result = client.call_tool(
        "message.send",
        {
            "project": PROJECT,
            "message_type": FIXTURE["message"]["message_type"],
            "text": FIXTURE["message"]["text"],
        },
        idempotency_key="sdk-live-message-%s" % RUN_ID,
    )
    assert isinstance(result.get("message_id"), str) and result["message_id"]
    return {"message_id": result["message_id"]}


step("mcp-message-send", message_send)


def deliverables():
    result = client.call_tool("task.deliverables", {"project": PROJECT, "task": TASK_ID})
    assert isinstance(result.get("artifacts"), list)
    facts = client.task_facts(PROJECT, TASK_ID)
    assert facts["side_effects"] is False
    assert facts["task_id"] == TASK_ID
    stats = client.capability_stats(PROJECT)
    assert stats["side_effects"] is False
    assert stats["authority"] == "diagnostic_only_non_authoritative"
    recovery = client.recovery_evidence(PROJECT, TASK_ID)
    assert recovery["task_state"] == "ready"
    assert recovery["verified"] is False
    ide = client.ide_workspace(PROJECT, TASK_ID)
    assert ide["side_effects"] is False
    assert ide["project"]["id"] == PROJECT
    assert ide["task_id"] == TASK_ID
    assert isinstance(ide["scoped_artifacts"], list)
    matrix = client.team_matrix()
    assert matrix["side_effects"] is False
    assert matrix["authority"] == "human_planning_non_authoritative"
    assert isinstance(matrix["teams"], list)
    assert isinstance(matrix["assignments"], list)
    pols = client.policies()
    assert pols["side_effects"] is False
    assert isinstance(pols["policies"], list)
    props = client.org_proposals()
    assert props["side_effects"] is False
    assert isinstance(props["proposals"], list)
    handoffs = client.harness_handoffs(PROJECT, TASK_ID)
    assert handoffs["side_effects"] is False
    assert handoffs["project_id"] == PROJECT
    assert handoffs["task_id"] == TASK_ID
    assert isinstance(handoffs["handoffs"], list)
    return {"artifacts": len(result["artifacts"])}


step("mcp-task-deliverables", deliverables)

def replay_window():
    replay = client.replay(PROJECT, task=TASK_ID, limit=5)
    assert replay["side_effects"] is False
    assert len(replay["frames"]) >= 1
    assert len(replay["states"]) >= 1
    return {
        "frames": len(replay["frames"]),
        "states": len(replay["states"]),
        "side_effects": replay["side_effects"],
    }


step("mcp-replay", replay_window)

def a2a_replay_window():
    replay = client.replay_a2a(PROJECT, task=TASK_ID, limit=5)
    assert replay["side_effects"] is False
    assert len(replay["frames"]) >= 1
    assert replay["protocol"] == FIXTURE["protocol"]
    return {"frames": len(replay["frames"]), "states": len(replay["states"])}


step("a2a-replay", a2a_replay_window)

print(json.dumps({"language": "python", "runId": RUN_ID, "results": results}, indent=2))
