// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHarnessHandoffWaitsForExplicitProcessExit(t *testing.T) {
	f := newLocalFixture(t)
	s := f.store
	const target = "mock-second"
	okVal[AgentIdentity](t)(s.CreateAgent(ctx, operator, "agent-2", DefaultWorkspace, target, "Second agent"))
	if err := s.RegisterMock(ctx, operator, "register-2", "demo", target); err != nil {
		t.Fatal(err)
	}
	b, _ := registerNamedLocalAdapter(t, s, "adapter-b")
	okVal[AgentRuntimeBinding](t)(s.BindAgentRuntime(ctx, operator, "bind-2", DefaultWorkspace, target, BindAgentRuntimeInput{
		ActiveAdapterID: b.ID, AllowedAdapters: []string{b.ID},
	}))
	marker := filepath.Join(t.TempDir(), "child.pid")
	done := make(chan error, 1)
	go func() {
		_, err := s.Execute(ctx, mock, "execute", "demo", f.task.ID, executionRequest(f.task, f.adapter, f.program, "child", marker))
		done <- err
	}()
	live := waitForRunning(t, s, f.task.ID)
	defer func() { _, _ = s.CancelExecution(ctx, operator, "stop", "demo", f.task.ID, live.ID, CancelExecution{}) }()
	var pid int
	for until := time.Now().Add(10 * time.Second); pid <= 0 && time.Now().Before(until); {
		time.Sleep(20 * time.Millisecond)
		raw, _ := os.ReadFile(marker)
		pid, _ = strconv.Atoi(string(raw))
	}
	if pid <= 0 || !processAliveForTest(pid) {
		t.Fatal("fixture child did not start")
	}
	h := NewHTTPHandler(s, func(*http.Request) (Principal, error) { return operator, nil })
	body := okVal[[]byte](t)(json.Marshal(HarnessHandoffInput{Version: f.task.Version, TargetActor: target, TargetAdapterID: b.ID, Reason: "fixture"}))
	move := func() *httptest.ResponseRecorder {
		return request(h, http.MethodPost, "/v1/projects/demo/tasks/"+f.task.ID+"/harness-handoff", "", "move", string(body))
	}
	before := move()
	var problem struct{ Error, Hint string }
	if err := json.Unmarshal(before.Body.Bytes(), &problem); err != nil || before.Code != 409 || problem.Error != "execution_busy" || !strings.Contains(problem.Hint, "ccctl execution-cancel") {
		t.Errorf("missing safe handoff guidance: status=%d code=%s hint=%q", before.Code, problem.Error, problem.Hint)
	}
	var cur Task
	if err := s.db.QueryRow("SELECT version,lease_id FROM cc_task WHERE tenant_id=? AND project_id='demo' AND id=?", operator.TenantID, f.task.ID).Scan(&cur.Version, &cur.LeaseID); err != nil {
		t.Fatal(err)
	}
	if cur.Version != f.task.Version || cur.LeaseID != f.task.LeaseID || !processAliveForTest(pid) || len(okVal[[]HarnessHandoffRecord](t)(s.ListHarnessHandoffs(ctx, operator, "demo", f.task.ID))) != 0 {
		t.Fatal("blocked handoff changed ownership or stopped the child")
	}
	stopped := okVal[Execution](t)(s.CancelExecution(ctx, operator, "stop", "demo", f.task.ID, live.ID, CancelExecution{}))
	if err := <-done; err != nil || stopped.TerminationUnconfirmed {
		t.Fatalf("runner did not settle: %v", err)
	}
	for until := time.Now().Add(5 * time.Second); processAliveForTest(pid) && time.Now().Before(until); {
		time.Sleep(20 * time.Millisecond)
	}
	if processAliveForTest(pid) {
		t.Fatal("old writer is still alive")
	}
	for i := 0; i < 2; i++ {
		res := move()
		var got HarnessHandoffRecord
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &got) != nil || got.Task.State != Ready || got.Task.AssignedClaimant != target {
			t.Fatalf("handoff after stop status=%d", res.Code)
		}
	}
	if len(okVal[[]HarnessHandoffRecord](t)(s.ListHarnessHandoffs(ctx, operator, "demo", f.task.ID))) != 1 {
		t.Fatal("expected one durable handoff")
	}
}

func TestExecutionCancelCLIWarnsBeforeUnconfirmedHandoff(t *testing.T) {
	f := newLocalFixture(t)
	insertUnconfirmedExecutionForRecovery(t, f.store, f.adapter.ID, f.task.ID, "unproven", ExecutionCancelled, -1)
	var path string
	if err := f.store.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	var out, warning bytes.Buffer
	code := RunCLI(ctx, []string{
		"execution-cancel", "--db", path, "--tenant", operator.TenantID, "--actor", operator.ActorID,
		"--project", "demo", "--task", f.task.ID, "--execution", "unproven", "--key", "probe",
	}, func(string) string { return "" }, &out, &warning, nil)
	var got Execution
	if code != 0 || json.Unmarshal(out.Bytes(), &got) != nil || !got.TerminationUnconfirmed || !strings.Contains(warning.String(), "handoff") || !strings.Contains(warning.String(), "new --key") {
		t.Fatalf("exit=%d pending=%v warning=%q", code, got.TerminationUnconfirmed, warning.String())
	}
}

func TestHarnessHandoffStopsExecutionVerifiesTargetAndRecordsObjectiveCheckpoint(t *testing.T) {
	s := setup(t)
	if _, err := s.CreateAgent(ctx, operator, "agent-2", DefaultWorkspace, "mock-2", "Second harness agent"); err != nil {
		t.Fatalf("CreateAgent mock-2: %v", err)
	}
	if err := s.RegisterMock(ctx, operator, "reg-mock-2", "demo", "mock-2"); err != nil {
		t.Fatalf("RegisterMock mock-2: %v", err)
	}
	adapterA, _ := registerNamedLocalAdapter(t, s, "adapter-a")
	adapterB, _ := registerNamedLocalAdapter(t, s, "adapter-b")
	if _, err := s.BindAgentRuntime(ctx, operator, "bind-1", DefaultWorkspace, mock.ActorID, BindAgentRuntimeInput{
		ActiveAdapterID: adapterA.ID, AllowedAdapters: []string{adapterA.ID},
	}); err != nil {
		t.Fatalf("BindAgentRuntime 1: %v", err)
	}
	if _, err := s.BindAgentRuntime(ctx, operator, "bind-2", DefaultWorkspace, "mock-2", BindAgentRuntimeInput{
		ActiveAdapterID: adapterB.ID, AllowedAdapters: []string{adapterB.ID},
	}); err != nil {
		t.Fatalf("BindAgentRuntime 2: %v", err)
	}

	task := start(t, s, create(t, s, "handoff-task"))
	handoffIn := HarnessHandoffInput{
		Version:         task.Version,
		TargetActor:     "mock-2",
		TargetAdapterID: adapterB.ID,
		Reason:          "Transfer execution to secondary harness adapter",
	}
	record, err := s.HandoffExecution(ctx, operator, "handoff-1", "demo", task.ID, handoffIn)
	if err != nil {
		t.Fatalf("HandoffExecution: %v", err)
	}
	if record.FromActor != mock.ActorID || record.FromAdapterID != adapterA.ID || record.ToActor != "mock-2" || record.ToAdapterID != adapterB.ID {
		t.Fatalf("unexpected handoff routing: %+v", record)
	}
	if record.PriorState != Running || record.Task.State != Ready || record.Task.AssignedClaimant != "mock-2" || record.Task.LeaseID != "" {
		t.Fatalf("unexpected handoff task state: %+v", record.Task)
	}
	if record.Checkpoint.ProjectID != "demo" || record.Checkpoint.TaskID != task.ID || record.Checkpoint.ContextText != "" || len(record.Checkpoint.FileSnapshot) != 0 || record.Checkpoint.AgentClaimInObjective {
		t.Fatalf("checkpoint violated portable objective contract: %+v", record.Checkpoint)
	}

	replay, err := s.HandoffExecution(ctx, operator, "handoff-1", "demo", task.ID, handoffIn)
	if err != nil {
		t.Fatalf("replay HandoffExecution: %v", err)
	}
	if replay.ID != record.ID || replay.TaskVersion != record.TaskVersion {
		t.Fatalf("idempotent replay diverged: orig=%+v replay=%+v", record, replay)
	}

	// Conflicting payload on the same idempotency key must fail cleanly.
	handoffConflict := handoffIn
	handoffConflict.Reason = "Different reason"
	_, err = s.HandoffExecution(ctx, operator, "handoff-1", "demo", task.ID, handoffConflict)
	requireError(t, err, ErrConflict)

	history, err := s.ListHarnessHandoffs(ctx, operator, "demo", task.ID)
	if err != nil {
		t.Fatalf("ListHarnessHandoffs: %v", err)
	}
	if len(history) != 1 || history[0].ID != record.ID {
		t.Fatalf("history = %+v", history)
	}

	// Target actor can claim the handed-off task cleanly while old claimant cannot.
	mock2 := Principal{TenantID: mock.TenantID, ActorID: "mock-2", Kind: Mock}
	if _, err := s.Claim(ctx, mock, "old-reclaim", "demo", task.ID, Claim{Version: record.Task.Version, LeaseSeconds: 60}); err == nil {
		t.Fatal("expected old actor claim to fail when task is assigned to mock-2")
	}
	claimed2, err := s.Claim(ctx, mock2, "new-claim", "demo", task.ID, Claim{Version: record.Task.Version, LeaseSeconds: 60})
	if err != nil {
		t.Fatalf("target claim: %v", err)
	}
	if claimed2.Claimant != "mock-2" || claimed2.State != Claimed {
		t.Fatalf("claimed2 = %+v", claimed2)
	}
}

func TestHarnessHandoffRequiresTargetRuntimeBinding(t *testing.T) {
	s := setup(t)
	okVal[AgentIdentity](t)(s.CreateAgent(ctx, operator, "target-agent", DefaultWorkspace, "target", "Target agent"))
	if err := s.RegisterMock(ctx, operator, "register-target", "demo", "target"); err != nil {
		t.Fatal(err)
	}
	adapter, _ := registerNamedLocalAdapter(t, s, "target-adapter")
	task := create(t, s, "binding-required")
	input := HarnessHandoffInput{
		Version: task.Version, TargetActor: "target", TargetAdapterID: adapter.ID, Reason: "Transfer to the selected harness",
	}
	_, err := s.HandoffExecution(ctx, operator, "handoff", "demo", task.ID, input)
	requireError(t, err, ErrDenied)
	current := okVal[Task](t)(s.GetTask(ctx, operator, "demo", task.ID))
	if current.Version != task.Version || current.AssignedClaimant != "" {
		t.Fatalf("rejected handoff changed task: %+v", current)
	}
	if history := okVal[[]HarnessHandoffRecord](t)(s.ListHarnessHandoffs(ctx, operator, "demo", task.ID)); len(history) != 0 {
		t.Fatalf("rejected handoff wrote history: %+v", history)
	}

	okVal[AgentRuntimeBinding](t)(s.BindAgentRuntime(ctx, operator, "bind-target", DefaultWorkspace, "target", BindAgentRuntimeInput{
		ActiveAdapterID: adapter.ID, AllowedAdapters: []string{adapter.ID},
	}))
	handoff := okVal[HarnessHandoffRecord](t)(s.HandoffExecution(ctx, operator, "handoff", "demo", task.ID, input))
	if handoff.ToAdapterID != adapter.ID || handoff.Task.AssignedClaimant != "target" {
		t.Fatalf("handoff target = %+v", handoff)
	}
}

func TestHarnessHandoffRejectsUntrustedInputsLeasesAndUnauthorizedActors(t *testing.T) {
	s := setup(t)
	viewer := secondHuman(t, s, "handoff-viewer", RoleViewer)
	otherOperator := secondHuman(t, s, "handoff-op-2", RoleOperator)
	if _, err := s.CreateAgent(ctx, operator, "agent-2", DefaultWorkspace, "mock-2", "Second harness"); err != nil {
		t.Fatalf("CreateAgent mock-2: %v", err)
	}
	if err := s.RegisterMock(ctx, operator, "reg-mock-2", "demo", "mock-2"); err != nil {
		t.Fatalf("RegisterMock mock-2: %v", err)
	}
	adapterB, _ := registerNamedLocalAdapter(t, s, "adapter-b")
	if _, err := s.BindAgentRuntime(ctx, operator, "bind-2", DefaultWorkspace, "mock-2", BindAgentRuntimeInput{
		ActiveAdapterID: adapterB.ID, AllowedAdapters: []string{adapterB.ID},
	}); err != nil {
		t.Fatalf("BindAgentRuntime: %v", err)
	}

	task := start(t, s, create(t, s, "lease-task"))

	// Agent and Viewer cannot initiate cross-harness handoffs.
	_, err := s.HandoffExecution(ctx, mock, "agent-handoff", "demo", task.ID, HarnessHandoffInput{
		Version: task.Version, TargetActor: "mock-2", TargetAdapterID: adapterB.ID, Reason: "Agent escalation",
	})
	requireError(t, err, ErrDenied)

	_, err = s.HandoffExecution(ctx, viewer, "viewer-handoff", "demo", task.ID, HarnessHandoffInput{
		Version: task.Version, TargetActor: "mock-2", TargetAdapterID: adapterB.ID, Reason: "Viewer escalation",
	})
	requireError(t, err, ErrDenied)

	// Untrusted context/file snapshots or promoted agent claims are always rejected.
	for _, bad := range []HarnessHandoffInput{
		{Version: task.Version, TargetActor: "mock-2", TargetAdapterID: adapterB.ID, Reason: "Leak", ContextText: "secret prompt"},
		{Version: task.Version, TargetActor: "mock-2", TargetAdapterID: adapterB.ID, Reason: "Leak", FileSnapshot: []string{"main.go"}},
		{Version: task.Version, TargetActor: "mock-2", TargetAdapterID: adapterB.ID, Reason: "Leak", AgentClaimInObjective: true},
	} {
		_, err := s.HandoffExecution(ctx, operator, "bad-input-"+bad.ContextText, "demo", task.ID, bad)
		requireError(t, err, ErrInvalid)
	}

	// Single-writer control lease protection: while operator holds control, neither missing lease nor another operator may hand off.
	held, err := s.TakeControl(ctx, operator, "take-ctrl", "demo", task.ID, HandoffRequest{
		Version: task.Version, Reason: "Inspect before handoff",
	})
	if err != nil {
		t.Fatalf("TakeControl: %v", err)
	}
	_, err = s.HandoffExecution(ctx, otherOperator, "other-op-handoff", "demo", task.ID, HarnessHandoffInput{
		Version: held.Version, TargetActor: "mock-2", TargetAdapterID: adapterB.ID, Reason: "Hijack lease", ControlLeaseID: held.ControlLeaseID,
	})
	requireError(t, err, ErrDenied)

	_, err = s.HandoffExecution(ctx, operator, "missing-lease-handoff", "demo", task.ID, HarnessHandoffInput{
		Version: held.Version, TargetActor: "mock-2", TargetAdapterID: adapterB.ID, Reason: "Missing lease",
	})
	requireError(t, err, ErrDenied)

	// Matching control lease succeeds and clears control ownership atomically.
	handed, err := s.HandoffExecution(ctx, operator, "valid-ctrl-handoff", "demo", task.ID, HarnessHandoffInput{
		Version: held.Version, TargetActor: "mock-2", TargetAdapterID: adapterB.ID, Reason: "Owner approved cross-harness handoff", ControlLeaseID: held.ControlLeaseID,
	})
	if err != nil {
		t.Fatalf("valid ctrl HandoffExecution: %v", err)
	}
	if !handed.ControlLeaseCleared || handed.Task.ControlOwner != "" || handed.Task.State != Ready {
		t.Fatalf("expected cleared control lease and ready state: %+v", handed)
	}
}

func TestHarnessHandoffHostRoutesAndSchemaMigrationFromVersion34(t *testing.T) {
	foundPost, foundGet := false, false
	for _, route := range HostRoutes() {
		if route.Path == "/v1/projects/{project}/tasks/{task}/harness-handoff" {
			foundPost = len(route.Methods) == 1 && route.Methods[0] == http.MethodPost
		}
		if route.Path == "/v1/projects/{project}/tasks/{task}/harness-handoffs" {
			foundGet = len(route.Methods) == 1 && route.Methods[0] == http.MethodGet
		}
	}
	if !foundPost || !foundGet {
		t.Fatalf("missing harness handoff HostRoutes: post=%v get=%v", foundPost, foundGet)
	}

	dbPath := filepath.Join(t.TempDir(), "v34.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql open: %v", err)
	}
	if _, err := raw.Exec(`DROP TABLE IF EXISTS cc_harness_handoff; PRAGMA user_version = 34;`); err != nil {
		raw.Close()
		t.Fatalf("downgrade v34: %v", err)
	}
	raw.Close()

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen migrate v34->current: %v", err)
	}
	defer reopened.Close()
	var version int
	if err := reopened.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != currentSchemaVersion {
		t.Fatalf("schema version = %d err=%v, want %d", version, err, currentSchemaVersion)
	}

	h, err := NewHostHTTPHandler(reopened, verifyFixtureSession, "")
	if err != nil {
		t.Fatalf("NewHostHTTPHandler: %v", err)
	}
	const origin = "http://localhost:14000"
	call := func(method, endpoint, session, orgHeader, key, body string) *httptest.ResponseRecorder {
		return hostRequest(h, method, endpoint, session, origin, key, body, func(r *http.Request) {
			if orgHeader != "" {
				r.Header.Set(OrganizationHeader, orgHeader)
			}
		})
	}
	_ = call
	orgResp := hostRequest(h, http.MethodPost, "/v1/organizations", "owner", origin, "org-init", `{"name":"Org Handoff"}`, nil)
	if orgResp.Code != 200 {
		t.Fatalf("org=%d %s", orgResp.Code, orgResp.Body.String())
	}
	var org Organization
	if err := json.Unmarshal(orgResp.Body.Bytes(), &org); err != nil {
		t.Fatal(err)
	}
	owner := Principal{TenantID: org.ID, ActorID: org.OwnerID, Kind: Human}
	_ = okVal[Project](t)(reopened.CreateProjectInWorkspace(ctx, owner, "p1", DefaultWorkspace, "demo", "Demo"))
	_ = okVal[AgentIdentity](t)(reopened.CreateAgent(ctx, owner, "a1", DefaultWorkspace, "mock-a", "Mock A"))
	if err := reopened.RegisterMock(ctx, owner, "reg-mock-a", "demo", "mock-a"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	program := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), program)
	adp, err := reopened.RegisterAdapter(ctx, owner, "adp-a", DefaultWorkspace, NewAdapter{
		ID: "adp-a", Kind: AdapterLocal, Version: "1.0.0", Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{Root: root, Programs: []string{program}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = hostRequest(h, http.MethodPost, "/v1/projects/demo/adapter-check-unused", "owner", origin, "", `{}`, nil)
	if _, err := reopened.CheckAdapterHealth(ctx, owner, "health-a", DefaultWorkspace, adp.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.BindAgentRuntime(ctx, owner, "bind-a", DefaultWorkspace, "mock-a", BindAgentRuntimeInput{
		ActiveAdapterID: adp.ID, AllowedAdapters: []string{adp.ID},
	}); err != nil {
		t.Fatal(err)
	}
	task := okVal[Task](t)(reopened.CreateTask(ctx, owner, "t1", "demo", taskInput("task-1")))
	if task.ID != "task-1" {
		t.Fatalf("task = %+v", task)
	}

	if w := hostRequest(h, http.MethodGet, "/v1/projects/demo/tasks/task-1/harness-handoffs", "", "", "", "", nil); w.Code != 401 {
		t.Fatalf("unauth GET = %d want 401", w.Code)
	}
	if w := hostRequest(h, http.MethodPost, "/v1/projects/demo/tasks/task-1/harness-handoff", "owner", "", "k0", `{}`, nil); w.Code != 403 {
		t.Fatalf("no origin POST = %d want 403", w.Code)
	}
	if w := hostRequest(h, http.MethodPost, "/v1/projects/demo/tasks/task-1/harness-handoff", "owner", origin, "k1", `{"version":1,"target_actor":"mock-a","target_adapter_id":"adp-a","reason":"Host route handoff"}`, nil); w.Code != 200 {
		t.Fatalf("POST handoff = %d %s", w.Code, w.Body.String())
	}
	if w := hostRequest(h, http.MethodGet, "/v1/projects/demo/tasks/task-1/harness-handoffs", "owner", "", "", "", nil); w.Code != 200 {
		t.Fatalf("GET handoffs = %d %s", w.Code, w.Body.String())
	}
}
