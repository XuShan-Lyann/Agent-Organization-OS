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
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type fixedSecrets map[string]Secret

func (f fixedSecrets) Resolve(_ context.Context, _ SecretScope, reference string) (Secret, error) {
	secret, ok := f[reference]
	if !ok {
		return Secret{}, errors.New("unknown credential reference")
	}
	return secret, nil
}

func setupWithSecrets(t *testing.T, resolver SecretResolver) *Store {
	t.Helper()
	s, err := OpenWithSecrets(filepath.Join(t.TempDir(), "test.db"), resolver)
	s = must(t, s, err)
	t.Cleanup(func() { _ = s.Close() })
	_, err = s.CreateOrganization(ctx, operator, "org", "Demo organization")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateProject(ctx, operator, "project", "demo", "Demo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAgent(ctx, operator, "agent", DefaultWorkspace, mock.ActorID, "Mock identity"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterMock(ctx, operator, "mock-reg", "demo", mock.ActorID); err != nil {
		t.Fatal(err)
	}
	return s
}

// sshTestServer accepts one password-authenticated account and answers exec
// requests without a shell: it records the exact command string and returns a
// fixed status. That is enough to prove client-side quoting and framing.
type sshTestServer struct {
	listener    net.Listener
	config      *ssh.ServerConfig
	fingerprint string
	mu          sync.Mutex
	commands    []string
	block       chan struct{}
}

func newSSHTestServer(t *testing.T) *sshTestServer {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	server := &sshTestServer{
		config: &ssh.ServerConfig{
			PasswordCallback: func(metadata ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
				if metadata.User() == "runner" && string(password) == "secret" {
					return nil, nil
				}
				return nil, errors.New("denied")
			},
		},
		fingerprint: ssh.FingerprintSHA256(signer.PublicKey()),
	}
	server.config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server.listener = listener
	go server.serve()
	t.Cleanup(func() { _ = listener.Close() })
	return server
}

func (s *sshTestServer) serve() {
	for {
		connection, err := s.listener.Accept()
		if err != nil {
			return
		}
		go s.handle(connection)
	}
}

func (s *sshTestServer) handle(connection net.Conn) {
	serverConn, channels, requests, err := ssh.NewServerConn(connection, s.config)
	if err != nil {
		_ = connection.Close()
		return
	}
	defer serverConn.Close()
	go ssh.DiscardRequests(requests)
	for newChannel := range channels {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		channel, channelRequests, err := newChannel.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer channel.Close()
			for request := range channelRequests {
				if request.Type != "exec" {
					_ = request.Reply(false, nil)
					continue
				}
				var payload struct{ Command string }
				if err := ssh.Unmarshal(request.Payload, &payload); err != nil {
					_ = request.Reply(false, nil)
					return
				}
				s.mu.Lock()
				s.commands = append(s.commands, payload.Command)
				s.mu.Unlock()
				status := uint32(0)
				if strings.Contains(payload.Command, "'fail'") {
					status = 7
					_, _ = channel.Write([]byte("ssh-failed\n"))
				} else {
					_, _ = channel.Write([]byte("ssh-ok\n"))
				}
				_ = request.Reply(true, nil)
				if s.block != nil && strings.Contains(payload.Command, "'block'") {
					select {
					case <-s.block:
					case <-time.After(10 * time.Second):
					}
				}
				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
				return
			}
		}()
	}
}

func (s *sshTestServer) port() int { return s.listener.Addr().(*net.TCPAddr).Port }

func (s *sshTestServer) lastCommand(t *testing.T) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.commands) - 1; i >= 0; i-- {
		command := s.commands[i]
		if !strings.HasPrefix(command, "rm -f ") && !strings.HasPrefix(command, "kill -TERM ") {
			return command
		}
	}
	t.Fatal("no SSH command recorded")
	return ""
}

func (s *sshTestServer) hasCommand(t *testing.T, prefix string) bool {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, command := range s.commands {
		if strings.HasPrefix(command, prefix) {
			return true
		}
	}
	return false
}

func sshAdapterFor(port int, fingerprint string) NewAdapter {
	return NewAdapter{
		ID: "ssh", Kind: AdapterSSH, Version: "1", CredentialRef: "ssh-main",
		Capabilities: AdapterCapabilities{MaxConcurrency: 1, FileSystem: "workspace", Network: true},
		SSH: &SSHAdapterConfig{
			Host: "127.0.0.1", Port: port, User: "runner",
			HostKeySHA256: fingerprint, RemoteDir: "/srv/agent",
			Programs: []string{"/srv/agent/helper"},
		},
	}
}

func TestSSHExecutionUsesPinnedHostKeyAndQuotedCommand(t *testing.T) {
	server := newSSHTestServer(t)
	s := setupWithSecrets(t, fixedSecrets{"ssh-main": {Password: []byte("secret")}})
	adapter, err := s.RegisterAdapter(ctx, operator, "adapter-ssh", DefaultWorkspace, sshAdapterFor(server.port(), server.fingerprint))
	adapter = must(t, adapter, err)
	adapter = checkHealth(t, s, "health-fix", adapter.ID)
	if adapter.Health != HealthHealthy {
		t.Fatalf("adapter=%+v", adapter)
	}
	task := create(t, s, "ssh-task")
	running := start(t, s, task)
	execution, err := s.Execute(ctx, mock, "ssh-exec", "demo", running.ID, executionRequest(running, adapter, "/srv/agent/helper", "echo", "it's ok"))
	execution = must(t, execution, err)
	if execution.State != ExecutionSucceeded || strings.TrimSpace(execution.Output) != "ssh-ok" {
		t.Fatalf("execution=%+v", execution)
	}
	want := "cd -- '/srv/agent' && setsid sh -c 'if [ -e \"$2\" ]; then exit 77; fi; echo $$ > \"$1\"; : > \"$2\"; shift 2; exec \"$@\"' sh " +
		posixQuote("/srv/agent/.cc-exec-"+execution.ID+".pid") + " " +
		posixQuote("/srv/agent/.cc-exec-"+execution.ID+".nonce") +
		" '/srv/agent/helper' 'echo' 'it'\\''s ok'"
	if command := server.lastCommand(t); command != want {
		t.Fatalf("command=%q want=%q", command, want)
	}
	failed, err := s.Execute(ctx, mock, "ssh-fail", "demo", running.ID, executionRequest(running, adapter, "/srv/agent/helper", "fail", "x"))
	failed = must(t, failed, err)
	if failed.State != ExecutionFailed || failed.ExitCode != 7 {
		t.Fatalf("failed=%+v", failed)
	}
}

func TestSSHCancellationTerminatesRemoteProcessGroup(t *testing.T) {
	server := newSSHTestServer(t)
	server.block = make(chan struct{})
	defer close(server.block)
	s := setupWithSecrets(t, fixedSecrets{"ssh-main": {Password: []byte("secret")}})
	adapter, err := s.RegisterAdapter(ctx, operator, "adapter-ssh-kill", DefaultWorkspace, sshAdapterFor(server.port(), server.fingerprint))
	adapter = must(t, adapter, err)
	adapter = checkHealth(t, s, "health-fix-kill", adapter.ID)
	task := create(t, s, "ssh-kill-task")
	running := start(t, s, task)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.Execute(ctx, mock, "ssh-kill-exec", "demo", running.ID,
			executionRequest(running, adapter, "/srv/agent/helper", "sleep", "block"))
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !server.hasCommand(t, "cd -- ") {
		if time.Now().After(deadline) {
			t.Fatal("remote command never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	executions, err := s.Executions(ctx, operator, "demo", running.ID)
	if err != nil || len(executions) != 1 {
		t.Fatalf("executions=%+v err=%v", executions, err)
	}
	_, err = s.CancelExecution(ctx, mock, "ssh-cancel-key", "demo", running.ID, executions[0].ID,
		CancelExecution{LeaseID: running.LeaseID})
	if err != nil {
		t.Fatal(err)
	}
	<-done
	if !server.hasCommand(t, "kill -TERM -$(cat ") {
		server.mu.Lock()
		recorded := append([]string(nil), server.commands...)
		server.mu.Unlock()
		t.Fatalf("cancellation did not signal the remote process group: %+v", recorded)
	}
	// Both server-generated markers are removed by the cancellation command;
	// a leftover nonce marker would let the same command run again later.
	executions, err2 := s.Executions(ctx, operator, "demo", running.ID)
	if err2 != nil || len(executions) != 1 {
		t.Fatalf("executions=%+v err=%v", executions, err2)
	}
	nonce := "/srv/agent/.cc-exec-" + executions[0].ID + ".nonce"
	server.mu.Lock()
	cleanup := ""
	for _, command := range server.commands {
		if strings.HasPrefix(command, "kill -TERM ") && strings.Contains(command, posixQuote(nonce)) {
			cleanup = command
			break
		}
	}
	server.mu.Unlock()
	if cleanup == "" {
		t.Fatalf("cancellation command did not remove the nonce marker %s", posixQuote(nonce))
	}
}

func TestSSHRejectsWrongPinnedFingerprint(t *testing.T) {
	server := newSSHTestServer(t)
	other := newSSHTestServer(t)
	s := setupWithSecrets(t, fixedSecrets{"ssh-main": {Password: []byte("secret")}})
	adapter, err := s.RegisterAdapter(ctx, operator, "adapter-ssh-wrong", DefaultWorkspace, sshAdapterFor(server.port(), other.fingerprint))
	adapter = must(t, adapter, err)
	adapter = checkHealth(t, s, "health-fix", adapter.ID)
	if adapter.Health != HealthUnhealthy || !strings.Contains(adapter.HealthDetail, "mismatch") {
		t.Fatalf("adapter=%+v", adapter)
	}
	task := create(t, s, "ssh-wrong-task")
	running := start(t, s, task)
	_, err = s.Execute(ctx, mock, "ssh-wrong-exec", "demo", running.ID, executionRequest(running, adapter, "/srv/agent/helper", "echo", "x"))
	requireError(t, err, ErrUnhealthy)
}

func TestSSHFailsClosedWithoutResolver(t *testing.T) {
	server := newSSHTestServer(t)
	s := setup(t)
	adapter, err := s.RegisterAdapter(ctx, operator, "adapter-ssh-nil", DefaultWorkspace, sshAdapterFor(server.port(), server.fingerprint))
	adapter = must(t, adapter, err)
	adapter = checkHealth(t, s, "health-fix", adapter.ID)
	if adapter.Health != HealthUnhealthy || !strings.Contains(adapter.HealthDetail, "resolver") {
		t.Fatalf("adapter=%+v", adapter)
	}
	task := create(t, s, "ssh-nil-task")
	running := start(t, s, task)
	_, err = s.Execute(ctx, mock, "ssh-nil-exec", "demo", running.ID, executionRequest(running, adapter, "/srv/agent/helper", "echo", "x"))
	requireError(t, err, ErrUnhealthy)
}

func TestSSHAdapterValidation(t *testing.T) {
	s := setup(t)
	base := sshAdapterFor(22, "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	base.CredentialRef = ""
	_, err := s.RegisterAdapter(ctx, operator, "ssh-invalid", DefaultWorkspace, base)
	requireError(t, err, ErrInvalid)
	base = sshAdapterFor(22, "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	base.SSH.RemoteDir = "/"
	base.CredentialRef = "ssh-main"
	_, err = s.RegisterAdapter(ctx, operator, "ssh-invalid-root", DefaultWorkspace, base)
	requireError(t, err, ErrInvalid)
	base = sshAdapterFor(22, "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	base.CredentialRef = "ssh-main"
	base.SSH.Programs = []string{"relative/helper"}
	_, err = s.RegisterAdapter(ctx, operator, "ssh-invalid-program", DefaultWorkspace, base)
	requireError(t, err, ErrInvalid)
	base = sshAdapterFor(22, "not-a-fingerprint")
	base.CredentialRef = "ssh-main"
	_, err = s.RegisterAdapter(ctx, operator, "ssh-invalid-fingerprint", DefaultWorkspace, base)
	requireError(t, err, ErrInvalid)
}

func TestSSHSecretResolverErrorIsReportedAsUnhealthy(t *testing.T) {
	server := newSSHTestServer(t)
	s := setupWithSecrets(t, fixedSecrets{})
	adapter, err := s.RegisterAdapter(ctx, operator, "adapter-ssh-missing", DefaultWorkspace, sshAdapterFor(server.port(), server.fingerprint))
	adapter = must(t, adapter, err)
	adapter = checkHealth(t, s, "health-fix", adapter.ID)
	if adapter.Health != HealthUnhealthy || !strings.Contains(adapter.HealthDetail, "unknown credential") {
		t.Fatalf("adapter=%+v", adapter)
	}
}

func TestSSHAuthMethodsRequireUsableSecret(t *testing.T) {
	if _, err := sshAuthMethods(Secret{}); err == nil {
		t.Fatal("empty secret accepted")
	}
	methods, err := sshAuthMethods(Secret{Password: []byte("x")})
	if err != nil || len(methods) != 1 {
		t.Fatalf("methods=%d err=%v", len(methods), err)
	}
	_, err = sshAuthMethods(Secret{PrivateKey: []byte("not a key")})
	if err == nil {
		t.Fatal("invalid private key accepted")
	}
}
