// Copyright 2025 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func registerNamedLocalAdapter(t *testing.T, s *Store, id string) (Adapter, string) {
	t.Helper()
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	adapter, err := s.RegisterAdapter(ctx, operator, "reg-"+id, DefaultWorkspace, NewAdapter{
		ID:           id,
		Kind:         AdapterLocal,
		Version:      "1.0.0",
		Capabilities: localCapabilities(),
		Local:        &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	adapter = must(t, adapter, err)
	adapter = checkHealth(t, s, "health-"+id, adapter.ID)
	return adapter, program
}

func TestAgentRuntimeBindSwitchAndExecutionEnforcement(t *testing.T) {
	s := setup(t)
	localA, progA := registerNamedLocalAdapter(t, s, "local-a")
	localB, progB := registerNamedLocalAdapter(t, s, "local-b")
	remoteCaps := AdapterCapabilities{
		Streaming: false, ForceCancel: true, Resumable: false,
		MaxConcurrency: 2, QueueDepth: 0, Network: true, FileSystem: "workspace",
	}
	remoteFixture := newRemoteFixture(t, "1.0.0", remoteCaps, []string{"/usr/bin/echo"})
	s.secrets = stubWebhookSecretResolver{secrets: map[string]Secret{
		"remote-cred": {RemoteToken: remoteFixture.token},
	}}
	remoteC, err := s.RegisterAdapter(ctx, operator, "reg-remote-c", DefaultWorkspace, NewAdapter{
		ID: "remote-c", Kind: AdapterRemote, Version: "1.0.0", Capabilities: remoteCaps, CredentialRef: "remote-cred",
		Remote: &RemoteAdapterConfig{
			Endpoint:      remoteFixture.server.URL,
			TLSSPKISHA256: remoteFixture.pin(),
			Programs:      []string{"/usr/bin/echo"},
		},
	})
	remoteC = must(t, remoteC, err)
	remoteC = checkHealth(t, s, "health-remote-c", remoteC.ID)

	// Unbound agent identity starts with version 0 and preserves backward-compatible
	// execution across workspace adapters.
	unbound, err := s.AgentRuntime(ctx, operator, DefaultWorkspace, mock.ActorID)
	unbound = must(t, unbound, err)
	if unbound.Version != 0 || unbound.ActiveAdapterID != "" || len(unbound.AllowedAdapters) != 0 {
		t.Fatalf("unexpected unbound runtime: %+v", unbound)
	}

	task := start(t, s, create(t, s, "fr010-task"))
	compatExec, err := s.Execute(ctx, mock, "exec-unbound-a", "demo", task.ID, executionRequest(task, localA, progA, "echo", "compat"))
	compatExec = must(t, compatExec, err)
	if compatExec.State != ExecutionSucceeded {
		t.Fatalf("compatExec = %+v", compatExec)
	}

	// Non-human principals and read/review roles cannot bind or switch runtimes.
	viewer := secondHuman(t, s, "rt-viewer", RoleViewer)
	reviewer := secondHuman(t, s, "rt-reviewer", RoleReviewer)
	for name, actor := range map[string]Principal{"mock": mock, "viewer": viewer, "reviewer": reviewer} {
		_, err = s.BindAgentRuntime(ctx, actor, "deny-bind-"+name, DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
			AllowedAdapters: []string{localA.ID, remoteC.ID},
			ActiveAdapterID: localA.ID,
		})
		requireError(t, err, ErrDenied)
		_, err = s.SwitchAgentRuntime(ctx, actor, "deny-switch-"+name, DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
			AdapterID: remoteC.ID, Version: 1, Reason: "unauthorized switch",
		})
		requireError(t, err, ErrDenied)
	}

	// Switching before binding fails cleanly.
	_, err = s.SwitchAgentRuntime(ctx, operator, "switch-unbound", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: localA.ID, Version: 1, Reason: "not bound yet",
	})
	requireError(t, err, ErrConflict)

	// Cross-workspace adapter cannot be bound to an identity in DefaultWorkspace.
	_, err = s.CreateWorkspace(ctx, operator, "ws-other", "other-ws", "Other WS")
	if err != nil {
		t.Fatal(err)
	}
	otherRoot := t.TempDir()
	otherProg := filepath.Join(otherRoot, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), otherProg)
	_, err = s.RegisterAdapter(ctx, operator, "reg-other-adapter", "other-ws", NewAdapter{
		ID: "other-adapter", Kind: AdapterLocal, Version: "1.0.0", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{Root: otherRoot, Programs: []string{otherProg}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.BindAgentRuntime(ctx, operator, "bind-cross-ws", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		AllowedAdapters: []string{"other-adapter"},
	})
	requireError(t, err, ErrNotFound)

	// Bind mock-1 to local-a and remote-c, with local-a active (local-b is deliberately excluded).
	bound, err := s.BindAgentRuntime(ctx, operator, "bind-1", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		AllowedAdapters: []string{localA.ID, remoteC.ID},
		ActiveAdapterID: localA.ID,
		Version:         0,
		Reason:          "initial runtime allowlist",
	})
	bound = must(t, bound, err)
	if bound.Version != 1 || bound.ActiveAdapterID != localA.ID || !slices.Equal(bound.AllowedAdapters, []string{localA.ID, remoteC.ID}) {
		t.Fatalf("bound = %+v", bound)
	}

	// Agents listing includes the runtime binding metadata.
	agents, err := s.Agents(ctx, viewer, DefaultWorkspace)
	agents = must(t, agents, err)
	if len(agents) != 1 || agents[0].ActiveAdapterID != localA.ID || agents[0].RuntimeVersion != 1 || len(agents[0].AllowedAdapters) != 2 {
		t.Fatalf("agents = %+v", agents)
	}

	// Execution on active local-a succeeds; direct execution on remote-c (allowed but inactive)
	// or local-b (unlisted) is default-denied by the platform.
	execA, err := s.Execute(ctx, mock, "exec-bound-a", "demo", task.ID, executionRequest(task, localA, progA, "echo", "on-local-a"))
	execA = must(t, execA, err)
	if execA.State != ExecutionSucceeded || execA.AdapterID != localA.ID {
		t.Fatalf("execA = %+v", execA)
	}
	_, err = s.Execute(ctx, mock, "exec-inactive-c", "demo", task.ID, executionRequest(task, remoteC, "/usr/bin/echo", "bypass"))
	requireError(t, err, ErrDenied)
	_, err = s.Execute(ctx, mock, "exec-unlisted-b", "demo", task.ID, executionRequest(task, localB, progB, "echo", "bypass"))
	requireError(t, err, ErrDenied)

	// Switching to an unlisted adapter is denied.
	_, err = s.SwitchAgentRuntime(ctx, operator, "switch-unlisted", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: localB.ID, Version: bound.Version, Reason: "unlisted",
	})
	requireError(t, err, ErrDenied)

	// Switching to an unprobed or disabled adapter in the allowlist fails closed.
	unprobedRoot := t.TempDir()
	unprobedProg := filepath.Join(unprobedRoot, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), unprobedProg)
	unprobed, err := s.RegisterAdapter(ctx, operator, "reg-unprobed", DefaultWorkspace, NewAdapter{
		ID: "local-unprobed", Kind: AdapterLocal, Version: "1.0.0", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{Root: unprobedRoot, Programs: []string{unprobedProg}},
	})
	unprobed = must(t, unprobed, err)
	rebound, err := s.BindAgentRuntime(ctx, operator, "bind-with-unprobed", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		AllowedAdapters: []string{localA.ID, remoteC.ID, unprobed.ID},
		ActiveAdapterID: localA.ID,
		Version:         bound.Version,
	})
	rebound = must(t, rebound, err)
	_, err = s.SwitchAgentRuntime(ctx, operator, "switch-unprobed", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: unprobed.ID, Version: rebound.Version, Reason: "unprobed target",
	})
	requireError(t, err, ErrUnhealthy)
	if _, err := s.DisableAdapter(ctx, operator, "disable-unprobed", DefaultWorkspace, unprobed.ID); err != nil {
		t.Fatal(err)
	}
	_, err = s.SwitchAgentRuntime(ctx, operator, "switch-disabled", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: unprobed.ID, Version: rebound.Version, Reason: "disabled target",
	})
	requireError(t, err, ErrConflict)

	// Switch the SAME identity on the SAME running task from local-a to remote-c.
	switched, err := s.SwitchAgentRuntime(ctx, operator, "switch-to-remote", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: remoteC.ID, Version: rebound.Version, Reason: "switch to remote connector",
	})
	switched = must(t, switched, err)
	if switched.Version != rebound.Version+1 || switched.ActiveAdapterID != remoteC.ID {
		t.Fatalf("switched = %+v", switched)
	}
	// Idempotent replay returns the same snapshot; stale version conflicts.
	replayedSwitch, err := s.SwitchAgentRuntime(ctx, operator, "switch-to-remote", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: remoteC.ID, Version: rebound.Version, Reason: "switch to remote connector",
	})
	replayedSwitch = must(t, replayedSwitch, err)
	if replayedSwitch.Version != switched.Version {
		t.Fatalf("replayedSwitch = %+v", replayedSwitch)
	}
	_, err = s.SwitchAgentRuntime(ctx, operator, "switch-stale", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: localA.ID, Version: rebound.Version, Reason: "stale version",
	})
	requireError(t, err, ErrConflict)

	// Now local-a is denied and remote-c succeeds under the same identity & task lease.
	_, err = s.Execute(ctx, mock, "exec-old-a", "demo", task.ID, executionRequest(task, localA, progA, "echo", "stale-runtime"))
	requireError(t, err, ErrDenied)
	execC, err := s.Execute(ctx, mock, "exec-remote-c", "demo", task.ID, executionRequest(task, remoteC, "/usr/bin/echo", "cross-runtime"))
	execC = must(t, execC, err)
	if execC.State != ExecutionSucceeded || execC.AdapterID != remoteC.ID || !strings.Contains(execC.Output, "hello from connector") {
		t.Fatalf("execC = %+v", execC)
	}

	// Governance events record binding and switching.
	govEvents, err := s.GovernanceEvents(ctx, operator, 0, 100)
	govEvents = must(t, govEvents, err)
	var actions []string
	for _, ev := range govEvents {
		actions = append(actions, ev.Action)
	}
	if !slices.Contains(actions, "agent.runtime_bound") || !slices.Contains(actions, "agent.runtime_switched") {
		t.Fatalf("missing runtime governance events: %v", actions)
	}
}

func TestAgentRuntimeSwitchBlockedDuringRunningExecutionAndHandoff(t *testing.T) {
	s := setup(t)
	localA, progA := registerNamedLocalAdapter(t, s, "local-run-a")
	localB, _ := registerNamedLocalAdapter(t, s, "local-run-b")

	bound, err := s.BindAgentRuntime(ctx, operator, "bind-guard", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		AllowedAdapters: []string{localA.ID, localB.ID},
		ActiveAdapterID: localA.ID,
		Version:         0,
	})
	bound = must(t, bound, err)

	task := start(t, s, create(t, s, "guard-task"))

	// Start a long-running execution and verify runtime switch/bind is blocked while running.
	doneCh := make(chan error, 1)
	go func() {
		_, execErr := s.Execute(ctx, mock, "exec-sleep", "demo", task.ID, ExecutionRequest{
			Version: task.Version, LeaseID: task.LeaseID, AdapterID: localA.ID,
			Argv: []string{progA, "sleep", "5000"}, TimeoutSeconds: 15,
		})
		doneCh <- execErr
	}()
	runningExec := waitForRunning(t, s, task.ID)

	_, err = s.SwitchAgentRuntime(ctx, operator, "switch-while-running", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: localB.ID, Version: bound.Version, Reason: "mid-flight switch",
	})
	requireError(t, err, ErrConflict)
	_, err = s.BindAgentRuntime(ctx, operator, "bind-while-running", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		AllowedAdapters: []string{localB.ID}, ActiveAdapterID: localB.ID, Version: bound.Version,
	})
	requireError(t, err, ErrConflict)

	if _, err := s.CancelExecution(ctx, operator, "cancel-guard-exec", "demo", task.ID, runningExec.ID, CancelExecution{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-doneCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for cancelled execution")
	}

	// Human handoff also blocks switching the agent's runtime until released.
	handoffTask := mustTask(t)(s.TakeControl(ctx, operator, "take-guard", "demo", task.ID, HandoffRequest{
		Version: task.Version, Reason: "manual takeover",
	}))
	_, err = s.SwitchAgentRuntime(ctx, operator, "switch-during-handoff", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: localB.ID, Version: bound.Version, Reason: "blocked by handoff",
	})
	requireError(t, err, ErrDenied)

	if _, err := s.ReleaseControl(ctx, operator, "release-guard", "demo", handoffTask.ID, HandoffRelease{
		Version: handoffTask.Version, LeaseID: handoffTask.ControlLeaseID, Reason: "done",
	}); err != nil {
		t.Fatal(err)
	}

	switched, err := s.SwitchAgentRuntime(ctx, operator, "switch-after-release", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: localB.ID, Version: bound.Version, Reason: "safe switch after release",
	})
	switched = must(t, switched, err)
	if switched.ActiveAdapterID != localB.ID {
		t.Fatalf("switched = %+v", switched)
	}

	// Disabling the agent blocks subsequent bind/switch.
	if _, err := s.DisableAgent(ctx, operator, "disable-mock1", DefaultWorkspace, mock.ActorID); err != nil {
		t.Fatal(err)
	}
	_, err = s.SwitchAgentRuntime(ctx, operator, "switch-disabled-agent", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: localA.ID, Version: switched.Version, Reason: "agent disabled",
	})
	requireError(t, err, ErrConflict)
}

func TestAgentRuntimeHTTPAndHostRoutes(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "host-rt.db"))
	s = must(t, s, err)
	defer s.Close()
	h, err := NewHostHTTPHandler(s, verifyFixtureSession, "")
	h = must(t, h, err)
	const origin = "http://localhost:14000"

	w := hostRequest(h, "POST", "/v1/organizations", "owner", origin, "rt-org", `{"name":"Org"}`, nil)
	if w.Code != 200 {
		t.Fatalf("create org status=%d body=%s", w.Code, w.Body.String())
	}
	var org Organization
	if err := json.Unmarshal(w.Body.Bytes(), &org); err != nil {
		t.Fatal(err)
	}
	ownerP := Principal{TenantID: org.ID, ActorID: org.OwnerID, Kind: Human}
	if _, err := s.CreateAgent(ctx, ownerP, "rt-create-agent", DefaultWorkspace, "agent-x", "Agent X"); err != nil {
		t.Fatal(err)
	}
	rootA := t.TempDir()
	progA := filepath.Join(rootA, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), progA)
	a1, err := s.RegisterAdapter(ctx, ownerP, "rt-a1", DefaultWorkspace, NewAdapter{
		ID: "adp-a", Kind: AdapterLocal, Version: "1", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{Root: rootA, Programs: []string{progA}},
	})
	a1 = must(t, a1, err)
	a1, err = s.CheckAdapterHealth(ctx, ownerP, "rt-h1", DefaultWorkspace, a1.ID)
	a1 = must(t, a1, err)
	rootB := t.TempDir()
	progB := filepath.Join(rootB, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), progB)
	a2, err := s.RegisterAdapter(ctx, ownerP, "rt-a2", DefaultWorkspace, NewAdapter{
		ID: "adp-b", Kind: AdapterLocal, Version: "1", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{Root: rootB, Programs: []string{progB}},
	})
	a2 = must(t, a2, err)
	a2, err = s.CheckAdapterHealth(ctx, ownerP, "rt-h2", DefaultWorkspace, a2.ID)
	a2 = must(t, a2, err)

	// HostRoutes keeps /adapters off the browser allowlist while exposing agent runtime governance routes.
	if res := hostRequest(h, "GET", "/v1/workspaces/default/adapters", "owner", "", "", "", nil); res.Code != 404 {
		t.Fatalf("GET adapters on host routes status=%d, want 404", res.Code)
	}
	if res := hostRequest(h, "GET", "/v1/workspaces/default/agents/agent-x/runtime", "owner", "", "", "", nil); res.Code != 200 {
		t.Fatalf("GET runtime status=%d body=%s", res.Code, res.Body.String())
	}
	// Cross-origin POST rejected.
	if res := hostRequest(h, "POST", "/v1/workspaces/default/agents/agent-x/runtime", "owner", "https://evil.example", "rt-bind-bad-origin", `{"allowed_adapters":["adp-a","adp-b"],"active_adapter_id":"adp-a","version":0}`, nil); res.Code != 403 {
		t.Fatalf("cross-origin status=%d", res.Code)
	}
	bindRes := hostRequest(h, "POST", "/v1/workspaces/default/agents/agent-x/runtime", "owner", origin, "rt-bind-1", `{"allowed_adapters":["adp-a","adp-b"],"active_adapter_id":"adp-a","version":0,"reason":"init"}`, nil)
	if bindRes.Code != 200 {
		t.Fatalf("bind status=%d body=%s", bindRes.Code, bindRes.Body.String())
	}
	switchRes := hostRequest(h, "POST", "/v1/workspaces/default/agents/agent-x/runtime/switch", "owner", origin, "rt-switch-1", `{"adapter_id":"adp-b","version":1,"reason":"failover"}`, nil)
	if switchRes.Code != 200 {
		t.Fatalf("switch status=%d body=%s", switchRes.Code, switchRes.Body.String())
	}
	var binding AgentRuntimeBinding
	if err := json.Unmarshal(switchRes.Body.Bytes(), &binding); err != nil || binding.ActiveAdapterID != "adp-b" || binding.Version != 2 {
		t.Fatalf("binding=%+v err=%v", binding, err)
	}
	agentsRes := hostRequest(h, "GET", "/v1/workspaces/default/agents", "owner", "", "", "", nil)
	if agentsRes.Code != 200 || !strings.Contains(agentsRes.Body.String(), `"active_adapter_id":"adp-b"`) {
		t.Fatalf("agents=%d body=%s", agentsRes.Code, agentsRes.Body.String())
	}
}

func TestAgentRuntimeMigrationFromVersion25(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v25.db")
	s := okVal[*Store](t)(Open(path))
	if _, err := s.CreateOrganization(ctx, operator, "mig-org", "Org"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, operator, "mig-proj", "demo", "Demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAgent(ctx, operator, "mig-ag", DefaultWorkspace, mock.ActorID, "Mock"); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`DROP TABLE IF EXISTS cc_agent_runtime`,
		`PRAGMA user_version = 25`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := okVal[*Store](t)(Open(path))
	defer reopened.Close()
	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("schema version = %d err=%v", version, err)
	}
	localA, _ := registerNamedLocalAdapter(t, reopened, "mig-local")
	bound := okVal[AgentRuntimeBinding](t)(reopened.BindAgentRuntime(ctx, operator, "mig-bind", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		AllowedAdapters: []string{localA.ID},
		ActiveAdapterID: localA.ID,
		Version:         0,
	}))
	if bound.Version != 1 || bound.ActiveAdapterID != localA.ID {
		t.Fatalf("bound = %+v", bound)
	}
	// Verify internal HTTP handler also serves the new routes.
	h := NewHTTPHandler(reopened, func(r *http.Request) (Principal, error) { return operator, nil })
	rec := request(h, http.MethodGet, "/v1/workspaces/default/agents/mock-1/runtime", "human", "", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"active_adapter_id":"mig-local"`) {
		t.Fatalf("GET runtime status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAgentRuntimeSwitchBlockedDuringCancelRequestedHandoff(t *testing.T) {
	s := setup(t)
	localA, _ := registerNamedLocalAdapter(t, s, "cancel-handoff-a")
	localB, _ := registerNamedLocalAdapter(t, s, "cancel-handoff-b")

	bound := okVal[AgentRuntimeBinding](t)(s.BindAgentRuntime(ctx, operator, "bind-ch", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		AllowedAdapters: []string{localA.ID, localB.ID},
		ActiveAdapterID: localA.ID,
		Version:         0,
	}))
	task := start(t, s, create(t, s, "cancel-handoff-task"))

	handoffTask := mustTask(t)(s.TakeControl(ctx, operator, "take-ch", "demo", task.ID, HandoffRequest{
		Version: task.Version, Reason: "human takeover before cancel request",
	}))
	cancelReqTask := mustTask(t)(s.RequestCancel(ctx, operator, "req-cancel-ch", "demo", handoffTask.ID, Versioned{
		Version: handoffTask.Version,
	}))
	if cancelReqTask.State != CancelRequested || cancelReqTask.ControlOwner == "" || cancelReqTask.ControlLeaseID == "" {
		t.Fatalf("unexpected task state after RequestCancel: %+v", cancelReqTask)
	}

	// Runtime mutations remain denied while the human session control lease is held
	// across CancelRequested.
	_, err := s.SwitchAgentRuntime(ctx, operator, "switch-ch-blocked", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: localB.ID, Version: bound.Version, Reason: "blocked during cancel_requested handoff",
	})
	requireError(t, err, ErrDenied)
	_, err = s.BindAgentRuntime(ctx, operator, "bind-ch-blocked", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		AllowedAdapters: []string{localB.ID}, ActiveAdapterID: localB.ID, Version: bound.Version,
	})
	requireError(t, err, ErrDenied)

	// Releasing the control lease keeps CancelRequested pending and restores runtime mutability.
	releasedTask := mustTask(t)(s.ReleaseControl(ctx, operator, "release-ch", "demo", cancelReqTask.ID, HandoffRelease{
		Version: cancelReqTask.Version, LeaseID: cancelReqTask.ControlLeaseID, Reason: "release control",
	}))
	if releasedTask.State != CancelRequested || releasedTask.ControlOwner != "" {
		t.Fatalf("unexpected task state after ReleaseControl: %+v", releasedTask)
	}
	switched := okVal[AgentRuntimeBinding](t)(s.SwitchAgentRuntime(ctx, operator, "switch-ch-ok", DefaultWorkspace, mock.ActorID, SwitchAgentRuntimeInput{
		AdapterID: localB.ID, Version: bound.Version, Reason: "switch allowed after release",
	}))
	if switched.ActiveAdapterID != localB.ID {
		t.Fatalf("switched = %+v", switched)
	}
}
