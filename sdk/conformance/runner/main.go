// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

// Command runner runs the existing SDK conformance scenarios against actual
// Go MCP/A2A handlers in a fresh, local-only synthetic Store. It never opens
// an existing database, accepts an external host, or inherits a real token.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	cc "github.com/the-open-agent/openagent/internal/commandcenter"
)

const (
	fixtureProject = "sdk-live-project"
	fixtureRunID   = "loopback"
)

type sharedFixture struct {
	Protocol string `json:"protocol"`
	Task     struct {
		IDPrefix string `json:"id_prefix"`
	} `json:"task"`
	Message struct {
		MessageType string `json:"message_type"`
		Text        string `json:"text"`
	} `json:"message"`
	RequiredTools []string `json:"required_tools"`
}

type domainObservation struct {
	TaskID    string
	Version   int64
	State     cc.State
	MessageID string
	Events    []cc.Event
}

type gateResult struct {
	Fixture         string `json:"fixture"`
	TypeScriptSteps int    `json:"typescript_steps"`
	PythonSteps     int    `json:"python_steps"`
	TaskCount       int    `json:"task_count"`
	MessageCount    int    `json:"message_count"`
	TaskVersion     int64  `json:"task_version"`
	ProjectEvents   int    `json:"project_events"`
	Idempotent      bool   `json:"idempotent"`
}

func loadFixture(repo string) (sharedFixture, error) {
	var fixture sharedFixture
	raw, err := os.ReadFile(filepath.Join(repo, "sdk", "conformance", "fixtures.json"))
	if err != nil {
		return fixture, err
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		return fixture, fmt.Errorf("read shared fixture: %w", err)
	}
	if fixture.Protocol != cc.A2AProtocolVersion || fixture.Task.IDPrefix == "" || len(fixture.RequiredTools) == 0 ||
		fixture.Message.MessageType != string(cc.MessageSend) || fixture.Message.Text == "" {
		return fixture, fmt.Errorf("shared fixture does not match the loopback scenario contract")
	}
	return fixture, nil
}

// Only pass the small OS environment needed to start interpreters. Never
// inherit provider credentials, CC_* values, proxies or language hooks.
func fixtureEnvironment(inherited []string, scratch, baseURL, secret string) []string {
	allowed := map[string]bool{
		"PATH": true, "SYSTEMROOT": true, "WINDIR": true, "PATHEXT": true,
		"LANG": true, "LC_ALL": true, "LC_CTYPE": true,
	}
	env := make([]string, 0, 16)
	for _, item := range inherited {
		key, _, ok := strings.Cut(item, "=")
		if ok && allowed[strings.ToUpper(key)] {
			env = append(env, item)
		}
	}
	return append(env,
		"TEMP="+scratch, "TMP="+scratch, "TMPDIR="+scratch,
		"NO_PROXY=127.0.0.1,localhost",
		"CC_BASE_URL="+baseURL, "CC_TOKEN="+secret,
		"CC_PROJECT="+fixtureProject, "CC_RUN_ID="+fixtureRunID,
	)
}

func safeDiagnostic(text, secret string) string {
	if secret != "" {
		text = strings.ReplaceAll(text, secret, "[redacted]")
	}
	text = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(text))
	if len(text) > 1200 {
		text = text[len(text)-1200:]
	}
	return text
}

func runClient(ctx context.Context, repo, language, executable string, args, env []string, secret string, want expectation) (clientReport, error) {
	command := exec.CommandContext(ctx, executable, args...)
	command.Dir = repo
	command.Env = env
	command.WaitDelay = 2 * time.Second
	raw, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return clientReport{}, fmt.Errorf("%s conformance process failed: %v: %s", language, err, safeDiagnostic(string(exit.Stderr), secret))
		}
		return clientReport{}, fmt.Errorf("start %s conformance process: %w", language, err)
	}
	return validateClientReport(raw, language, want)
}

func observeDomain(ctx context.Context, store *cc.Store, actor cc.Principal, fixture sharedFixture, report clientReport, taskID string) (domainObservation, error) {
	graph, err := store.TaskGraph(ctx, actor, fixtureProject)
	if err != nil {
		return domainObservation{}, err
	}
	if graph.Truncated || len(graph.Tasks) != 1 || len(graph.Dependencies) != 0 ||
		graph.Tasks[0].ID != taskID || graph.Tasks[0].State != cc.Ready || graph.Tasks[0].Version != 1 {
		return domainObservation{}, fmt.Errorf("expected exactly one unchanged ready task in the fixture Store")
	}
	messages, err := store.Messages(ctx, actor, fixtureProject, 0, 100, "")
	if err != nil {
		return domainObservation{}, err
	}
	if len(messages) != 1 || messages[0].ID != report.Results[4].Detail["message_id"] ||
		string(messages[0].Type) != fixture.Message.MessageType || messages[0].Text != fixture.Message.Text {
		return domainObservation{}, fmt.Errorf("expected exactly one matching persisted collaboration message")
	}
	events, err := store.Events(ctx, actor, fixtureProject, 0, 500)
	if err != nil {
		return domainObservation{}, err
	}
	created, sent := 0, 0
	for _, event := range events {
		switch event.Type {
		case "task.created":
			if event.TaskID != taskID {
				return domainObservation{}, fmt.Errorf("unexpected task creation event in fixture Store")
			}
			created++
		case "message.sent":
			sent++
		}
	}
	if len(events) >= 500 || created != 1 || sent != 1 {
		return domainObservation{}, fmt.Errorf("expected exactly one task creation and one message event")
	}
	return domainObservation{TaskID: taskID, Version: 1, State: cc.Ready, MessageID: messages[0].ID, Events: events}, nil
}

// Both live scripts perform the same two writes. The first must append only
// those events; the second must leave the complete domain event stream intact.
func validateDomainDelta(before, after []cc.Event, taskID string) error {
	if len(after) != len(before)+2 || !slices.Equal(before, after[:len(before)]) {
		return fmt.Errorf("fixture domain event stream changed beyond the two expected writes")
	}
	created, sent := after[len(before)], after[len(before)+1]
	if created.Type != "task.created" || created.TaskID != taskID || sent.Type != "message.sent" || sent.TaskID != "" {
		return fmt.Errorf("fixture domain events do not match task creation and the project message")
	}
	return nil
}

func loopback(repo, node, python string) (result gateResult, err error) {
	fixture, err := loadFixture(repo)
	if err != nil {
		return result, err
	}
	node, err = exec.LookPath(node)
	if err != nil {
		return result, fmt.Errorf("Node interpreter is required: %w", err)
	}
	python, err = exec.LookPath(python)
	if err != nil {
		return result, fmt.Errorf("Python interpreter is required: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	scratch, err := os.MkdirTemp("", "cc-sdk-loopback-")
	if err != nil {
		return result, err
	}
	defer func() {
		// Only clean up the unique fixture directory created by this call.
		if cleanupErr := os.RemoveAll(scratch); err == nil && cleanupErr != nil {
			err = fmt.Errorf("remove temporary fixture: %w", cleanupErr)
		}
	}()
	store, err := cc.Open(filepath.Join(scratch, "fixture.db"))
	if err != nil {
		return result, err
	}
	defer func() {
		if closeErr := store.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	actor := cc.Principal{TenantID: "sdk-fixture-org", ActorID: "sdk-fixture-operator", Kind: cc.Human}
	if _, err = store.CreateOrganization(ctx, actor, "fixture-org", "Synthetic SDK organization"); err != nil {
		return result, err
	}
	if _, err = store.CreateProject(ctx, actor, "fixture-project", fixtureProject, "Synthetic SDK project"); err != nil {
		return result, err
	}
	issued, err := store.CreateAccessToken(ctx, actor, "fixture-token", cc.DefaultWorkspace, cc.NewAccessToken{
		Name: "loopback SDK fixture", Scopes: []cc.AccessTokenScope{cc.ScopeRead, cc.ScopeTaskCreate, cc.ScopeMessageSend}, ExpiresInDays: 1,
	})
	if err != nil {
		return result, err
	}
	baseline, err := store.Events(ctx, actor, fixtureProject, 0, 500)
	if err != nil {
		return result, err
	}
	// Only mount the routes exercised by the existing live scenario set. The
	// standard httptest server binds a loopback address, never a public host.
	mux := http.NewServeMux()
	mux.Handle("POST "+cc.MCPPath, cc.NewMCPHandler(store))
	a2a := cc.NewA2AHandler(store)
	mux.Handle("GET "+cc.A2APrefix+"/agent-card", a2a)
	mux.Handle("POST "+cc.A2APrefix+"/tasks", a2a)
	mux.Handle("GET "+cc.A2APrefix+"/tasks/{project}/{task}", a2a)
	mux.Handle("GET "+cc.A2APrefix+"/projects/{project}/replay", a2a)
	server := httptest.NewServer(mux)
	defer server.Close()
	env := fixtureEnvironment(os.Environ(), scratch, server.URL+cc.HostPrefix, issued.Secret)
	taskID := fixture.Task.IDPrefix + fixtureRunID
	want := expectation{runID: fixtureRunID, taskID: taskID, workspace: cc.DefaultWorkspace, protocol: fixture.Protocol, minTools: len(fixture.RequiredTools)}
	ts, err := runClient(ctx, repo, "typescript", node, []string{"--experimental-strip-types", filepath.Join(repo, "sdk", "typescript", "tests", "live.mjs")}, env, issued.Secret, want)
	if err != nil {
		return result, err
	}
	first, err := observeDomain(ctx, store, actor, fixture, ts, taskID)
	if err != nil {
		return result, err
	}
	if err := validateDomainDelta(baseline, first.Events, taskID); err != nil {
		return result, err
	}
	py, err := runClient(ctx, repo, "python", python, []string{"-I", "-B", filepath.Join(repo, "sdk", "python", "tests", "live.py")}, env, issued.Secret, want)
	if err != nil {
		return result, err
	}
	if err := compareClientReports(ts, py); err != nil {
		return result, err
	}
	second, err := observeDomain(ctx, store, actor, fixture, py, taskID)
	if err != nil {
		return result, err
	}
	if !reflect.DeepEqual(first, second) {
		return result, fmt.Errorf("second client changed persisted task, message or domain events")
	}
	if _, err := store.RevokeAccessToken(ctx, actor, "fixture-revoke", cc.DefaultWorkspace, issued.Token.ID); err != nil {
		return result, err
	}
	if _, _, err := store.AuthenticateAccessToken(ctx, issued.Secret); !errors.Is(err, cc.ErrDenied) {
		return result, fmt.Errorf("fixture credential did not become inactive after revocation")
	}
	return gateResult{
		Fixture: "go-http-loopback", TypeScriptSteps: len(ts.Results), PythonSteps: len(py.Results),
		TaskCount: 1, MessageCount: 1, TaskVersion: second.Version, ProjectEvents: len(second.Events), Idempotent: true,
	}, nil
}

func main() {
	node := flag.String("node", "node", "installed Node.js interpreter")
	python := flag.String("python", "python", "installed Python interpreter")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "run from the repository root: go run ./sdk/conformance/runner [-node path] [-python path]")
		os.Exit(1)
	}
	repo, err := filepath.Abs(".")
	if err == nil {
		var result gateResult
		result, err = loopback(repo, *node, *python)
		if err == nil {
			err = json.NewEncoder(os.Stdout).Encode(result)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "SDK loopback conformance failed:", err)
		os.Exit(1)
	}
}
