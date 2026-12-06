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
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"time"
)

// The remote connector speaks one narrow HTTPS protocol. Every request is
// signed with a host-resolved bearer token plus a fresh nonce and timestamp, so
// a captured request cannot be replayed after the freshness window, and every
// response is signed and bound to the request nonce. The TLS public key is
// pinned, which keeps a compromised CA or DNS answer from impersonating the
// connector.
//
//	GET    {endpoint}/v1/capabilities          negotiate manifest and health
//	POST   {endpoint}/v1/executions            start one idempotent execution
//	GET    {endpoint}/v1/executions/{id}       recover a lost response
//	DELETE {endpoint}/v1/executions/{id}       cancel
const (
	remoteTimestampWindow = 60 * time.Second
	remoteMaxResponse     = 512 << 10
	remoteRecoveryTries   = 3
	remoteCancelTimeout   = 2 * time.Second
)

type remoteManifest struct {
	ProtocolVersion string              `json:"protocol_version"`
	AdapterVersion  string              `json:"adapter_version"`
	Capabilities    AdapterCapabilities `json:"capabilities"`
	Programs        []string            `json:"programs"`
}

type remoteExecuteRequest struct {
	ExecutionID    string   `json:"execution_id"`
	Argv           []string `json:"argv"`
	MaxOutputBytes int64    `json:"max_output_bytes"`
}

type remoteExecution struct {
	State           ExecutionState `json:"state"`
	ExitCode        int            `json:"exit_code"`
	Output          string         `json:"output"`
	OutputTruncated bool           `json:"output_truncated"`
	DurationMS      int64          `json:"duration_ms"`
	Error           string         `json:"error"`
}

type remoteCancelResponse struct {
	Cancelled bool `json:"cancelled"`
}

func (s *Store) remoteToken(ctx context.Context, scope SecretScope, reference string) ([]byte, error) {
	if s.secrets == nil {
		return nil, errors.New("adapter credential resolver is not configured")
	}
	secret, err := s.secrets.Resolve(ctx, scope, reference)
	if err != nil {
		return nil, fmt.Errorf("resolve credential reference: %w", err)
	}
	if len(secret.RemoteToken) < 16 {
		return nil, errors.New("remote connector token is missing or too short")
	}
	return secret.RemoteToken, nil
}

func remoteHTTPClient(cfg *RemoteAdapterConfig) (*http.Client, error) {
	pinned, err := base64.RawStdEncoding.DecodeString(cfg.TLSSPKISHA256)
	if err != nil || len(pinned) != 32 {
		return nil, ErrInvalid
	}
	verify := func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return errors.New("remote connector presented no certificate")
		}
		cert, err := x509.ParseCertificate(rawCerts[0])
		if err != nil {
			return err
		}
		now := time.Now()
		if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
			return errors.New("remote connector certificate is not currently valid")
		}
		sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
		if !hmac.Equal(sum[:], pinned) {
			return errors.New("remote connector TLS public key does not match the pin")
		}
		return nil
	}
	// InsecureSkipVerify disables CA-chain and hostname checks only because the
	// leaf public key is pinned and its validity window is enforced above. A
	// standard root pool would add little when the exact key is already known.
	transport := &http.Transport{
		Proxy:                 nil,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true, VerifyPeerCertificate: verify},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{Transport: transport}, nil
}

func remoteRequestBody(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func remoteRequestSignature(token []byte, method, uri, timestamp, nonce, bodyHash string) string {
	mac := hmac.New(sha256.New, token)
	_, _ = mac.Write([]byte(method + "\n" + uri + "\n" + timestamp + "\n" + nonce + "\n" + bodyHash))
	return hex.EncodeToString(mac.Sum(nil))
}

func remoteResponseSignature(token []byte, timestamp, nonce, bodyHash string) string {
	mac := hmac.New(sha256.New, token)
	_, _ = mac.Write([]byte("response\n" + timestamp + "\n" + nonce + "\n" + bodyHash))
	return hex.EncodeToString(mac.Sum(nil))
}

// remoteCall performs one signed request and verifies the signed response. The
// returned body has already passed the size bound and the signature check.
func remoteCall(ctx context.Context, client *http.Client, cfg *RemoteAdapterConfig, token []byte, method, suffix string, body []byte) (int, []byte, error) {
	uri := cfg.Endpoint + suffix
	req, err := http.NewRequestWithContext(ctx, method, uri, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	nonceRaw := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, nonceRaw); err != nil {
		return 0, nil, err
	}
	nonce := hex.EncodeToString(nonceRaw)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-CC-Timestamp", timestamp)
	req.Header.Set("X-CC-Nonce", nonce)
	req.Header.Set("X-CC-Signature", "sha256="+remoteRequestSignature(token, method, uri, timestamp, nonce, remoteRequestBody(body)))
	if method == http.MethodPost {
		req.Header.Set("Idempotency-Key", executionIDFromRequest(body))
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, remoteMaxResponse+1))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if len(data) > remoteMaxResponse {
		return resp.StatusCode, nil, errors.New("remote connector response exceeded its bound")
	}
	echoedNonce := resp.Header.Get("X-CC-Nonce")
	echoedTimestamp := resp.Header.Get("X-CC-Timestamp")
	signature := strings.TrimPrefix(resp.Header.Get("X-CC-Signature"), "sha256=")
	if echoedNonce != nonce || signature == "" {
		return resp.StatusCode, nil, errors.New("remote connector response is not signed for this request")
	}
	if echoedTimestamp == "" {
		echoedTimestamp = timestamp
	}
	want := remoteResponseSignature(token, echoedTimestamp, echoedNonce, remoteRequestBody(data))
	if !hmac.Equal([]byte(strings.ToLower(signature)), []byte(want)) {
		return resp.StatusCode, nil, errors.New("remote connector response signature is invalid")
	}
	return resp.StatusCode, data, nil
}

func executionIDFromRequest(body []byte) string {
	var probe struct {
		ExecutionID string `json:"execution_id"`
	}
	if len(body) == 0 || json.Unmarshal(body, &probe) != nil {
		return ""
	}
	return probe.ExecutionID
}

func (s *Store) probeRemote(ctx context.Context, scope SecretScope, cfg *RemoteAdapterConfig, reference, adapterVersion string, capabilities AdapterCapabilities) (AdapterHealth, string) {
	token, err := s.remoteToken(ctx, scope, reference)
	if err != nil {
		return HealthUnhealthy, boundedError(err)
	}
	client, err := remoteHTTPClient(cfg)
	if err != nil {
		return HealthUnhealthy, boundedError(err)
	}
	status, data, err := remoteCall(ctx, client, cfg, token, http.MethodGet, "/v1/capabilities", nil)
	if err != nil {
		return HealthUnhealthy, healthDetail(err.Error())
	}
	if status != http.StatusOK {
		return HealthUnhealthy, healthDetail(fmt.Sprintf("connector returned status %d", status))
	}
	var manifest remoteManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return HealthUnhealthy, "connector returned an invalid manifest"
	}
	if err := verifyRemoteManifest(manifest, adapterVersion, capabilities, cfg.Programs); err != nil {
		return HealthUnhealthy, healthDetail(err.Error())
	}
	return HealthHealthy, "remote capability manifest negotiated over pinned TLS"
}

func verifyRemoteManifest(manifest remoteManifest, adapterVersion string, capabilities AdapterCapabilities, programs []string) error {
	if manifest.ProtocolVersion != ProtocolVersion {
		return fmt.Errorf("connector protocol %q is not compatible with %q", manifest.ProtocolVersion, ProtocolVersion)
	}
	if manifest.AdapterVersion != adapterVersion {
		return fmt.Errorf("connector version %q does not match registered version %q", manifest.AdapterVersion, adapterVersion)
	}
	if !reflect.DeepEqual(manifest.Capabilities, capabilities) {
		return errors.New("connector capabilities do not match the registered manifest")
	}
	if len(manifest.Programs) != len(programs) {
		return errors.New("connector program allowlist does not match the registered manifest")
	}
	seen := make(map[string]bool, len(programs))
	for _, program := range programs {
		seen[program] = true
	}
	for _, program := range manifest.Programs {
		if !seen[program] {
			return errors.New("connector program allowlist does not match the registered manifest")
		}
	}
	return nil
}

// runRemote starts one execution and recovers the result if the response is lost
// in transit. The execution id is the idempotency key, so a recovery GET or a
// connector-side retry can never start the same command twice.
func (s *Store) runRemote(ctx context.Context, scope SecretScope, id string, cfg *RemoteAdapterConfig, reference string, argv []string, maxOutput int64) executionOutcome {
	token, err := s.remoteToken(ctx, scope, reference)
	if err != nil {
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(err)}
	}
	client, err := remoteHTTPClient(cfg)
	if err != nil {
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(err)}
	}
	body, err := json.Marshal(remoteExecuteRequest{ExecutionID: id, Argv: argv, MaxOutputBytes: maxOutput})
	if err != nil {
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(err)}
	}

	type started struct {
		status int
		data   []byte
		err    error
	}
	done := make(chan started, 1)
	go func() {
		status, data, err := remoteCall(ctx, client, cfg, token, http.MethodPost, "/v1/executions", body)
		done <- started{status, data, err}
	}()

	select {
	case <-ctx.Done():
		return s.interruptRemote(ctx, id, cfg, token, client, maxOutput)
	case result := <-done:
		if result.err == nil && result.status >= 200 && result.status < 300 {
			if outcome, ok := remoteOutcomeStrict(result.data, maxOutput); ok {
				return outcome
			}
		}
		if ctx.Err() != nil {
			return s.interruptRemote(ctx, id, cfg, token, client, maxOutput)
		}
		// A dropped or invalid response is not proof that nothing ran.
		if recovered, ok := s.recoverRemote(ctx, id, cfg, token, client, maxOutput); ok {
			return recovered
		}
		if ctx.Err() != nil {
			return s.interruptRemote(ctx, id, cfg, token, client, maxOutput)
		}
		if result.err != nil {
			return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: boundedError(result.err), TerminationUnknown: true}
		}
		if result.status < 200 || result.status > 299 {
			return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: fmt.Sprintf("connector returned status %d", result.status), TerminationUnknown: true}
		}
		return executionOutcome{State: ExecutionFailed, ExitCode: -1, Error: "connector returned an invalid execution record", TerminationUnknown: true}
	}
}

func (s *Store) recoverRemote(ctx context.Context, id string, cfg *RemoteAdapterConfig, token []byte, client *http.Client, maxOutput int64) (executionOutcome, bool) {
	for attempt := 0; attempt < remoteRecoveryTries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return executionOutcome{}, false
			case <-time.After(time.Duration(attempt) * 200 * time.Millisecond):
			}
		}
		status, data, err := remoteCall(ctx, client, cfg, token, http.MethodGet, "/v1/executions/"+id, nil)
		if err != nil || status != http.StatusOK {
			continue
		}
		if outcome, ok := remoteOutcomeStrict(data, maxOutput); ok {
			return outcome, true
		}
	}
	return executionOutcome{}, false
}

func (s *Store) interruptRemote(ctx context.Context, id string, cfg *RemoteAdapterConfig, token []byte, client *http.Client, maxOutput int64) executionOutcome {
	cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), remoteCancelTimeout)
	defer cancel()
	_, _, _ = remoteCall(cancelCtx, client, cfg, token, http.MethodDelete, "/v1/executions/"+id, nil)

	// A DELETE acknowledgment can mean that a stop was requested. Only a
	// signed terminal execution record confirms that the runner has stopped.
	confirmCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), remoteCancelTimeout)
	defer stop()
	_, confirmed := s.recoverRemote(confirmCtx, id, cfg, token, client, maxOutput)
	if errors.Is(context.Cause(ctx), errExecutionCancelled) {
		return executionOutcome{State: ExecutionCancelled, ExitCode: -1, Error: "cancelled by operator", TerminationUnknown: !confirmed}
	}
	return executionOutcome{State: ExecutionTimedOut, ExitCode: -1, Error: "execution exceeded its deadline", TerminationUnknown: !confirmed}
}

// A later explicit cancellation can check for a signed terminal record when
// the original runner could not confirm exit. This only reads the existing
// execution ID and never replays its command.
func (s *Store) confirmRemoteTermination(ctx context.Context, tenant string, execution Execution, adapter Adapter) bool {
	requester, ok := strings.CutPrefix(execution.RequestedBy, string(Mock)+":")
	if !ok || !validID(requester) || adapter.Remote == nil {
		return false
	}
	scope := SecretScope{TenantID: tenant, WorkspaceID: execution.WorkspaceID, ActorID: requester}
	token, err := s.remoteToken(ctx, scope, adapter.CredentialRef)
	if err != nil {
		return false
	}
	client, err := remoteHTTPClient(adapter.Remote)
	if err != nil {
		return false
	}
	_, confirmed := s.recoverRemote(ctx, execution.ID, adapter.Remote, token, client, 0)
	return confirmed
}

func remoteOutcomeStrict(data []byte, maxOutput int64) (executionOutcome, bool) {
	if maxOutput < 0 {
		maxOutput = 0
	}
	var record remoteExecution
	if err := json.Unmarshal(data, &record); err != nil {
		return executionOutcome{}, false
	}
	switch record.State {
	case ExecutionSucceeded, ExecutionFailed, ExecutionCancelled, ExecutionTimedOut, ExecutionQuotaExhausted, ExecutionAuthRequired:
	default:
		return executionOutcome{}, false
	}
	output := record.Output
	truncated := record.OutputTruncated
	if int64(len(output)) > maxOutput {
		output = output[:maxOutput]
		truncated = true
	}
	if record.DurationMS < 0 {
		record.DurationMS = 0
	}
	message := ""
	if record.Error != "" {
		message = boundedError(errors.New(record.Error))
	}
	return executionOutcome{
		State: record.State, ExitCode: record.ExitCode, Output: output, Truncated: truncated,
		Duration: time.Duration(record.DurationMS) * time.Millisecond, Error: message,
	}, true
}
