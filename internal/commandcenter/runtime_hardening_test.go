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
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestSSHHandshakeHonoursContextDeadline keeps the handshake bounded when a
// peer accepts TCP and then never sends its version string. Before the deadline
// fix, net.Dialer.Timeout only covered the connect and ssh.NewClientConn could
// block forever.
func TestSSHHandshakeHonoursContextDeadline(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	accepted := make(chan net.Conn, 1)
	go func() {
		connection, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		accepted <- connection
	}()
	t.Cleanup(func() {
		select {
		case connection := <-accepted:
			_ = connection.Close()
		default:
		}
	})

	s := setupWithSecrets(t, fixedSecrets{"ssh-main": {Password: []byte("secret")}})
	port := listener.Addr().(*net.TCPAddr).Port
	cfg := &SSHAdapterConfig{
		Host: "127.0.0.1", Port: port, User: "runner",
		HostKeySHA256: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		RemoteDir:     "/srv/agent", Programs: []string{"/srv/agent/helper"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	scope := SecretScope{TenantID: operator.TenantID, WorkspaceID: DefaultWorkspace, ActorID: operator.ActorID}

	started := time.Now()
	client, err := s.dialSSH(ctx, scope, cfg, "ssh-main")
	elapsed := time.Since(started)
	if err == nil {
		_ = client.Close()
		t.Fatal("handshake against a silent peer succeeded")
	}
	if !strings.Contains(err.Error(), "SSH handshake") {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("handshake was not bounded by the context deadline: %s", elapsed)
	}
}

// TestRunGuardedConvertsPanicToFailedOutcome proves a panicking adapter still
// yields a terminal outcome, so the execution row cannot be left "running".
func TestRunGuardedConvertsPanicToFailedOutcome(t *testing.T) {
	outcome := runGuarded(time.Now(), func() executionOutcome {
		panic("adapter blew up")
	})
	if outcome.State != ExecutionFailed || outcome.ExitCode != -1 {
		t.Fatalf("outcome=%+v", outcome)
	}
	if !strings.Contains(outcome.Error, "execution panicked: adapter blew up") {
		t.Fatalf("error=%q", outcome.Error)
	}
	if outcome.Duration < 0 {
		t.Fatalf("duration=%s", outcome.Duration)
	}

	normal := runGuarded(time.Now(), func() executionOutcome {
		return executionOutcome{State: ExecutionSucceeded, Output: "ok"}
	})
	if normal.State != ExecutionSucceeded || normal.Output != "ok" {
		t.Fatalf("outcome=%+v", normal)
	}
}

// TestBoundedBufferConcurrentWritersStayBounded exercises the SSH stdout and
// stderr pumps, which write from two goroutines into one buffer. Run under
// -race, the shared mutex is what makes this test meaningful.
func TestBoundedBufferConcurrentWritersStayBounded(t *testing.T) {
	buffer := &boundedBuffer{limit: 1024}
	var wait sync.WaitGroup
	for writer := 0; writer < 8; writer++ {
		wait.Add(1)
		go func(id int) {
			defer wait.Done()
			chunk := []byte(strings.Repeat(fmt.Sprintf("%d", id), 64))
			for i := 0; i < 100; i++ {
				n, err := buffer.Write(chunk)
				if err != nil || n != len(chunk) {
					t.Errorf("write n=%d err=%v", n, err)
					return
				}
			}
		}(writer)
	}
	wait.Wait()
	if got := len(buffer.String()); got != 1024 {
		t.Fatalf("buffered=%d want=1024", got)
	}
	if !buffer.Truncated() {
		t.Fatal("truncation was not reported")
	}
}
