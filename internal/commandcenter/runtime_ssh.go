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
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// dialSSH opens one TCP connection and performs the SSH handshake against the
// fingerprint pinned in the adapter configuration. Credentials are resolved at
// dial time and are never written to the database or to an event.
func (s *Store) dialSSH(ctx context.Context, scope SecretScope, cfg *SSHAdapterConfig, reference string) (*ssh.Client, error) {
	if s.secrets == nil {
		return nil, errors.New("adapter credential resolver is not configured")
	}
	if cfg == nil {
		return nil, ErrUnsupported
	}
	secret, err := s.secrets.Resolve(ctx, scope, reference)
	if err != nil {
		return nil, fmt.Errorf("resolve credential reference: %w", err)
	}
	methods, err := sshAuthMethodsAt(secret, s.now(), cfg.User)
	if err != nil {
		return nil, err
	}
	address := net.JoinHostPort(strings.Trim(cfg.Host, "[]"), strconv.Itoa(cfg.Port))
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	// Dialer.Timeout bounds only the TCP connect. A peer that accepts the socket
	// and then stalls mid-handshake would otherwise block forever, because
	// ssh.ClientConfig.Timeout is not consulted by ssh.NewClientConn.
	deadline := time.Now().Add(5 * time.Second)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, err
	}
	clientConfig := &ssh.ClientConfig{
		User:            cfg.User,
		Auth:            methods,
		HostKeyCallback: pinnedHostKey(cfg.HostKeySHA256),
		Timeout:         5 * time.Second,
	}
	clientConn, channels, requests, err := ssh.NewClientConn(conn, address, clientConfig)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("SSH handshake: %w", err)
	}
	// The handshake is over; execution lifetime is governed by the run context
	// and the per-session timeout instead of the connection deadline.
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = clientConn.Close()
		return nil, err
	}
	return ssh.NewClient(clientConn, channels, requests), nil
}

func sshAuthMethods(secret Secret) ([]ssh.AuthMethod, error) {
	return sshAuthMethodsAt(secret, time.Now(), "")
}

func parsePrivateKeySigner(secret Secret) (ssh.Signer, error) {
	if len(secret.Passphrase) > 0 {
		return ssh.ParsePrivateKeyWithPassphrase(secret.PrivateKey, secret.Passphrase)
	}
	return ssh.ParsePrivateKey(secret.PrivateKey)
}

func sshAuthMethodsAt(secret Secret, now time.Time, user string) ([]ssh.AuthMethod, error) {
	if len(secret.Certificate) > 0 {
		if len(secret.PrivateKey) == 0 {
			return nil, errors.New("SSH certificate requires private_key")
		}
		signer, err := parsePrivateKeySigner(secret)
		if err != nil {
			return nil, fmt.Errorf("parse SSH private key: %w", err)
		}
		pubKey, _, _, _, err := ssh.ParseAuthorizedKey(secret.Certificate)
		if err != nil {
			return nil, fmt.Errorf("parse SSH certificate: %w", err)
		}
		cert, ok := pubKey.(*ssh.Certificate)
		if !ok || cert.CertType != ssh.UserCert {
			return nil, errors.New("SSH credential is not a user certificate")
		}
		nowUnix := now.Unix()
		if nowUnix < 0 || cert.ValidAfter > uint64(nowUnix) || (cert.ValidBefore != ssh.CertTimeInfinity && uint64(nowUnix) >= cert.ValidBefore) {
			return nil, errors.New("SSH user certificate is expired or not yet valid")
		}
		if len(cert.ValidPrincipals) > 0 && (user == "" || !slices.Contains(cert.ValidPrincipals, user)) {
			return nil, errors.New("SSH user certificate principal does not match adapter user")
		}
		certSigner, err := ssh.NewCertSigner(cert, signer)
		if err != nil {
			return nil, fmt.Errorf("bind SSH certificate to private key: %w", err)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(certSigner)}, nil
	}
	var methods []ssh.AuthMethod
	if len(secret.Password) > 0 {
		methods = append(methods, ssh.Password(string(secret.Password)))
	}
	if len(secret.PrivateKey) > 0 {
		signer, err := parsePrivateKeySigner(secret)
		if err != nil {
			return nil, fmt.Errorf("parse SSH private key: %w", err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if len(methods) == 0 {
		return nil, errors.New("credential reference has no usable secret")
	}
	return methods, nil
}

// pinnedHostKey never learns trust on first use: a mismatch fails the handshake.
func pinnedHostKey(fingerprint string) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		actual := ssh.FingerprintSHA256(key)
		if subtle.ConstantTimeCompare([]byte(actual), []byte(fingerprint)) != 1 {
			return fmt.Errorf("pinned host key mismatch, presented %s", actual)
		}
		return nil
	}
}

const sshConfirmAttempts = 3

// runSSH starts one remote command in a fresh session, collects bounded output
// and closes the session. No agent forwarding, subsystem or PTY is requested.
func (s *Store) runSSH(ctx context.Context, scope SecretScope, id string, cfg *SSHAdapterConfig, reference string, argv []string, maxOutput int64) (outcome executionOutcome) {
	client, err := s.dialSSH(ctx, scope, cfg, reference)
	if err != nil {
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(err)}
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(err)}
	}
	defer session.Close()
	output := &boundedBuffer{limit: int(maxOutput)}
	session.Stdout, session.Stderr = output, output
	pidfile := path.Join(cfg.RemoteDir, ".cc-exec-"+id+".pid")
	nonceFile := path.Join(cfg.RemoteDir, ".cc-exec-"+id+".nonce")
	defer func() {
		if !outcome.TerminationUnknown {
			s.cleanupSSHProcessGroup(client, pidfile, nonceFile)
		}
	}()
	if err := session.Start(sshCommand(cfg.RemoteDir, argv, pidfile, nonceFile)); err != nil {
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Output: output.String(), Truncated: output.Truncated(), Error: boundedError(err), TerminationUnknown: true}
	}
	done := make(chan error, 1)
	go func() { done <- session.Wait() }()
	select {
	case waitErr := <-done:
		outcome = executionOutcome{Output: output.String(), Truncated: output.Truncated(), TerminationUnknown: ctx.Err() != nil}
		if waitErr == nil {
			outcome.State = ExecutionSucceeded
			return outcome
		}
		var exitErr *ssh.ExitError
		if errors.As(waitErr, &exitErr) {
			outcome.State = ExecutionFailed
			outcome.ExitCode = exitErr.ExitStatus()
			outcome.Error = "remote process exited with code " + strconv.Itoa(outcome.ExitCode)
			return outcome
		}
		outcome.State = ExecutionFailed
		outcome.ExitCode = -1
		outcome.Error = boundedError(waitErr)
		outcome.TerminationUnknown = true
		return outcome
	case <-ctx.Done():
		// Signal the whole remote process group before the session itself. The
		// wrapper records its session leader PID in a server-generated pidfile;
		// a negative PID in kill addresses every descendant, not just the exec
		// target. The session signal remains as a bounded fallback. The pidfile
		// stays on the remote host when termination is unconfirmed so a later
		// CancelExecution can escalate to SIGKILL and verify exit.
		s.terminateSSHProcessGroup(client, pidfile, nonceFile)
		_ = session.Signal(ssh.SIGKILL)
		_ = session.Close()
		_ = client.Close()
		<-done
		// Closing the channel shows that the local session has ended. The
		// SSH protocol cannot prove that descendants on the remote host exited.
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Output: output.String(), Truncated: output.Truncated(), Error: boundedError(ctx.Err()), TerminationUnknown: true}
	}
}

// terminateSSHProcessGroup sends TERM to the remote session leader's process
// group and removes the nonce marker, keeping pidfile for later confirmation.
// It uses a separate SSH session so it still works when the original command
// session is unresponsive. Every value in the command is either fixed or
// server-generated; no caller text is interpolated.
func (s *Store) terminateSSHProcessGroup(client *ssh.Client, pidfile, nonceFile string) {
	if client == nil || pidfile == "" {
		return
	}
	session, err := client.NewSession()
	if err != nil {
		return
	}
	defer session.Close()
	_ = session.Run("kill -TERM -$(cat " + posixQuote(pidfile) + ") 2>/dev/null; rm -f " + posixQuote(nonceFile))
}

// sshConfirmTerminationCommand escalates SIGKILL to the recorded process group,
// verifies no member remains alive via kill -0, removes the pid/nonce markers,
// and prints a unique per-probe challenge token on stdout only after all checks
// pass. Invalid, empty, root/init (<=1), zero-prefixed, or symlinked pidfiles
// fail closed before signaling.
func sshConfirmTerminationCommand(pidfile, nonceFile, challenge string) string {
	return "sh -c '" +
		`if [ ! -f "$1" ] || [ -L "$1" ]; then exit 2; fi; ` +
		`pgid=$(cat "$1" 2>/dev/null | tr -d "[:space:]"); ` +
		`case "$pgid" in ""|1|0*|*[!0-9]*) exit 3 ;; esac; ` +
		`kill -KILL -"$pgid" 2>/dev/null || true; ` +
		`if kill -0 -"$pgid" 2>/dev/null; then exit 4; fi; ` +
		`rm -f "$1" "$2" || exit 5; ` +
		`printf "CC_SSH_TERMINATED %s\n" "$3"` +
		"' sh " + posixQuote(pidfile) + " " + posixQuote(nonceFile) + " " + posixQuote(challenge)
}

// confirmSSHTermination verifies against the remote SSH host that a previously
// unconfirmed process group has exited after SIGKILL before clearing the task
// fence. It never replays the command and fails closed on missing credentials,
// missing/invalid pidfiles, surviving processes, spoofed output, or timeouts.
func (s *Store) confirmSSHTermination(ctx context.Context, tenant string, execution Execution, adapter Adapter) bool {
	if adapter.Kind != AdapterSSH || adapter.SSH == nil || !validID(execution.ID) {
		return false
	}
	requester, ok := strings.CutPrefix(execution.RequestedBy, string(Mock)+":")
	if !ok || !validID(requester) {
		return false
	}
	scope := SecretScope{TenantID: tenant, WorkspaceID: execution.WorkspaceID, ActorID: requester}
	client, err := s.dialSSH(ctx, scope, adapter.SSH, adapter.CredentialRef)
	if err != nil {
		return false
	}
	defer client.Close()

	pidfile := path.Join(adapter.SSH.RemoteDir, ".cc-exec-"+execution.ID+".pid")
	nonceFile := path.Join(adapter.SSH.RemoteDir, ".cc-exec-"+execution.ID+".nonce")

	for attempt := 0; attempt < sshConfirmAttempts; attempt++ {
		if attempt > 0 {
			delay := time.Duration(attempt) * 150 * time.Millisecond
			select {
			case <-ctx.Done():
				return false
			case <-time.After(delay):
			}
		}
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return false
		}
		challenge := hex.EncodeToString(nonce[:])
		session, err := client.NewSession()
		if err != nil {
			return false
		}
		output := &boundedBuffer{limit: 256}
		session.Stdout = output
		session.Stderr = io.Discard
		runDone := make(chan error, 1)
		go func() {
			runDone <- session.Run(sshConfirmTerminationCommand(pidfile, nonceFile, challenge))
		}()
		var runErr error
		select {
		case runErr = <-runDone:
			_ = session.Close()
		case <-ctx.Done():
			_ = session.Close()
			_ = client.Close()
			<-runDone
			return false
		}
		if runErr == nil && ctx.Err() == nil && !output.Truncated() && strings.TrimSpace(output.String()) == "CC_SSH_TERMINATED "+challenge {
			return true
		}
		var exitErr *ssh.ExitError
		if errors.As(runErr, &exitErr) && exitErr.ExitStatus() == 4 {
			continue
		}
		return false
	}
	return false
}

// cleanupSSHProcessGroup removes a completed execution's pidfile and nonce
// marker. It runs in a separate session and never affects the recorded
// command outcome.
func (s *Store) cleanupSSHProcessGroup(client *ssh.Client, pidfile, nonceFile string) {
	if client == nil || pidfile == "" {
		return
	}
	session, err := client.NewSession()
	if err != nil {
		return
	}
	defer session.Close()
	_ = session.Run("rm -f " + posixQuote(pidfile) + " " + posixQuote(nonceFile))
}

// sshCommand is a fixed wrapper: change to the declared directory, start the
// command in its own session/process group via setsid, refuse a replayed
// execution through a one-time nonce marker, record the group leader PID, then
// exec the argv array. Every segment is POSIX single-quoted, so no
// user-controlled text can introduce shell syntax. The inner script uses
// positional parameters only; argv is never concatenated into shell source.
// The nonce file is created server-side and removed on completion or
// cancellation, so the exact command cannot be re-run by a client that
// replays it against the same remote account.
func sshCommand(remoteDir string, argv []string, pidfile, nonceFile string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = posixQuote(arg)
	}
	return "cd -- " + posixQuote(remoteDir) +
		" && setsid sh -c 'if [ -e \"$2\" ]; then exit 77; fi; echo $$ > \"$1\"; : > \"$2\"; shift 2; exec \"$@\"' sh " +
		posixQuote(pidfile) + " " + posixQuote(nonceFile) + " " + strings.Join(quoted, " ")
}

func posixQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
