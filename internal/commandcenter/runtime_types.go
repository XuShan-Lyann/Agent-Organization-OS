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
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Secret is credential material resolved by the host from an external secret
// store. It is never written to the Command Center database, logs, events or
// API responses.
type Secret struct {
	Password      []byte
	PrivateKey    []byte
	Passphrase    []byte
	WebhookSecret []byte
	// RemoteToken authenticates outbound remote-connector requests. It is a
	// short-lived bearer material resolved per call, never persisted in adapter
	// configuration.
	RemoteToken []byte
}

// SecretScope binds every credential lookup to the tenant, workspace and actor
// on whose behalf the adapter or webhook acts. A resolver must not use a
// reference from one scope to read material stored for another scope.
type SecretScope struct {
	TenantID    string
	WorkspaceID string
	ActorID     string
}

// SecretResolver maps a scoped opaque credential reference to host-held
// material. A nil resolver makes every SSH health check and execution fail
// closed.
type SecretResolver interface {
	Resolve(ctx context.Context, scope SecretScope, reference string) (Secret, error)
}

type AdapterKind string

const (
	AdapterLocal  AdapterKind = "local"
	AdapterSSH    AdapterKind = "ssh"
	AdapterRemote AdapterKind = "remote"
)

type AdapterHealth string

const (
	HealthUnknown        AdapterHealth = "unknown"
	HealthHealthy        AdapterHealth = "healthy"
	HealthUnhealthy      AdapterHealth = "unhealthy"
	HealthAuthRequired   AdapterHealth = "auth_required"
	HealthQuotaExhausted AdapterHealth = "quota_exhausted"
)

// AdapterCapabilities is a mandatory declaration. The current increment
// implements only bounded, non-streaming, non-resumable execution, so a
// manifest that claims otherwise is rejected instead of being overstated.
type AdapterCapabilities struct {
	Streaming      bool `json:"streaming"`
	ForceCancel    bool `json:"force_cancel"`
	Resumable      bool `json:"resumable"`
	MaxConcurrency int  `json:"max_concurrency"`
	// QueueDepth is the number of callers that may wait for a busy adapter
	// slot. Zero keeps immediate ErrBusy admission; the bound is server-side.
	QueueDepth int    `json:"queue_depth"`
	Network    bool   `json:"network"`
	FileSystem string `json:"file_system"`
}

// LocalAdapterConfig confines a local runner to one resolved workspace root.
// Programs are absolute paths inside that root; the runner never uses a shell,
// PATH lookup or a caller-supplied working directory.
type LocalAdapterConfig struct {
	Root string `json:"root"`
	// ResolvedRoot is the symlink-resolved form of Root. Root stays the lexical
	// allowlist base so already-declared program paths keep working, while
	// operators and the UI can see the path the runner actually resolves to.
	ResolvedRoot string   `json:"resolved_root,omitempty"`
	Programs     []string `json:"programs"`
	// MemoryLimitBytes is an optional OS-enforced cap on the whole process
	// tree. It is enforced deterministically on Windows (Job Object memory
	// limits apply from the first byte); on platforms without a deterministic
	// in-process mechanism the declaration is rejected instead of being
	// silently ignored.
	MemoryLimitBytes int64 `json:"memory_limit_bytes"`
	// CpuRatePercent is an optional Windows CPU rate cap (1-100) for the
	// process tree. It throttles rather than kills: the OS schedules the tree
	// for at most that share of one processor core per scheduling period, so
	// its effect depends on the host scheduler and cannot be asserted like a
	// hard allocation failure.
	CpuRatePercent int `json:"cpu_rate_percent"`
	// RuntimeHome pins an isolated OS user/container home directory outside
	// the task workspace and host user's credential directories. When empty,
	// each execution provisions an ephemeral isolated runtime home.
	RuntimeHome string `json:"runtime_home,omitempty"`
	// Isolation declares stronger OS-user or hardened container boundaries
	// beyond process-level RuntimeHome isolation. Unsupported platforms or
	// unconfigured container runtimes fail closed with ErrUnsupported.
	Isolation *OSIsolationConfig `json:"isolation,omitempty"`
}

// OSIsolationMode identifies the execution isolation boundary for local
// adapters.
type OSIsolationMode string

const (
	IsolationProcessHome OSIsolationMode = "process_home"
	IsolationOSUser      OSIsolationMode = "os_user"
	IsolationContainer   OSIsolationMode = "container"
)

// OSIsolationConfig declares low-privilege OS user or hardened container
// execution constraints. Privileged UID/GID 0 and unhardened containers are
// rejected at registration time.
type OSIsolationConfig struct {
	Mode                OSIsolationMode `json:"mode"`
	RunAsUID            int             `json:"run_as_uid,omitempty"`
	RunAsGID            int             `json:"run_as_gid,omitempty"`
	ContainerImage      string          `json:"container_image,omitempty"`
	ReadOnlyRootFS      bool            `json:"read_only_root_fs,omitempty"`
	DropAllCapabilities bool            `json:"drop_all_capabilities,omitempty"`
}

// CLIAdapterContract locks one CLI harness adapter to an expected binary
// version and output protocol so upgrades, auth failures, quota responses and
// format drift fail closed instead of looking like generic task errors.
type CLIAdapterContract struct {
	CLIName                 string   `json:"cli_name"`
	LockedVersion           string   `json:"locked_version"`
	OutputProtocol          string   `json:"output_protocol"`
	RequireStructuredOutput bool     `json:"require_structured_output,omitempty"`
	VersionArgs             []string `json:"version_args,omitempty"`
	// Program pins which declared program answers the version probe. When
	// empty, the first declared program is used for backward compatibility.
	Program string `json:"program,omitempty"`
}

// CLIUsage records subscription-oriented observable consumption rather than
// only dollar cost. When a CLI does not report structured usage, the platform
// estimates usage from execution count and measured duration with Estimated=true.
type CLIUsage struct {
	Calls      int64 `json:"calls"`
	Rounds     int64 `json:"rounds"`
	DurationMS int64 `json:"duration_ms"`
	Tokens     int64 `json:"tokens,omitempty"`
	Estimated  bool  `json:"estimated"`
}

// NewSubscriptionQuota declares workspace-level concurrency and daily usage
// ceilings bound to one shared CLI subscription or account login.
type NewSubscriptionQuota struct {
	MaxConcurrency       int   `json:"max_concurrency"`
	MaxCallsPerDay       int64 `json:"max_calls_per_day"`
	MaxRoundsPerTask     int64 `json:"max_rounds_per_task"`
	MaxDurationMSPerDay  int64 `json:"max_duration_ms_per_day"`
	MaxTasksPerDay       int64 `json:"max_tasks_per_day"`
	MaxCallsPerTask      int64 `json:"max_calls_per_task"`
	MaxDurationMSPerTask int64 `json:"max_duration_ms_per_task"`
	Version              int64 `json:"version"`
}

type SubscriptionQuota struct {
	WorkspaceID          string `json:"workspace_id"`
	SubscriptionID       string `json:"subscription_id"`
	MaxConcurrency       int    `json:"max_concurrency"`
	MaxCallsPerDay       int64  `json:"max_calls_per_day"`
	MaxRoundsPerTask     int64  `json:"max_rounds_per_task"`
	MaxDurationMSPerDay  int64  `json:"max_duration_ms_per_day"`
	MaxTasksPerDay       int64  `json:"max_tasks_per_day"`
	MaxCallsPerTask      int64  `json:"max_calls_per_task"`
	MaxDurationMSPerTask int64  `json:"max_duration_ms_per_task"`
	WindowDay            string `json:"window_day"`
	CallsToday           int64  `json:"calls_today"`
	DurationMSToday      int64  `json:"duration_ms_today"`
	TasksToday           int64  `json:"tasks_today"`
	Version              int64  `json:"version"`
	UpdatedBy            string `json:"updated_by,omitempty"`
	UpdatedAt            int64  `json:"updated_at"`
}

// QuotaDeferral returns a running or claimed task to ready without consuming a
// task retry attempt or recording a failed artifact when an adapter hits a
// subscription rate/quota ceiling.
type QuotaDeferral struct {
	LeaseCommand
	AdapterID  string `json:"adapter_id"`
	ErrorClass string `json:"error_class"`
	RetryAfter int64  `json:"retry_after,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// SSHAdapterConfig pins one host key, one low-privilege account and one remote
// directory. Credential material is referenced, never embedded.
type SSHAdapterConfig struct {
	Host          string   `json:"host"`
	Port          int      `json:"port"`
	User          string   `json:"user"`
	HostKeySHA256 string   `json:"host_key_sha256"`
	RemoteDir     string   `json:"remote_dir"`
	Programs      []string `json:"programs"`
}

// RemoteAdapterConfig describes one TLS connector reached over HTTPS. The
// endpoint must be HTTPS, the TLS public key is pinned by SPKI SHA-256, and the
// bearer token is resolved from the host secret store for every call. Programs
// remain an absolute-path allowlist; the connector must echo the same manifest.
type RemoteAdapterConfig struct {
	Endpoint      string   `json:"endpoint"`
	TLSSPKISHA256 string   `json:"tls_spki_sha256"`
	Programs      []string `json:"programs"`
}

type NewAdapter struct {
	ID                         string               `json:"id"`
	Kind                       AdapterKind          `json:"kind"`
	Version                    string               `json:"version"`
	Capabilities               AdapterCapabilities  `json:"capabilities"`
	CredentialRef              string               `json:"credential_ref"`
	SubscriptionID             string               `json:"subscription_id,omitempty"`
	SubscriptionMaxConcurrency int                  `json:"subscription_max_concurrency,omitempty"`
	Local                      *LocalAdapterConfig  `json:"local,omitempty"`
	SSH                        *SSHAdapterConfig    `json:"ssh,omitempty"`
	Remote                     *RemoteAdapterConfig `json:"remote,omitempty"`
	CLI                        *CLIAdapterContract  `json:"cli,omitempty"`
}

type Adapter struct {
	WorkspaceID      string               `json:"workspace_id"`
	ID               string               `json:"id"`
	Kind             AdapterKind          `json:"kind"`
	Version          string               `json:"version"`
	Capabilities     AdapterCapabilities  `json:"capabilities"`
	CredentialRef    string               `json:"credential_ref,omitempty"`
	SubscriptionID   string               `json:"subscription_id,omitempty"`
	Local            *LocalAdapterConfig  `json:"local,omitempty"`
	SSH              *SSHAdapterConfig    `json:"ssh,omitempty"`
	Remote           *RemoteAdapterConfig `json:"remote,omitempty"`
	CLI              *CLIAdapterContract  `json:"cli,omitempty"`
	Enabled          bool                 `json:"enabled"`
	Health           AdapterHealth        `json:"health"`
	HealthDetail     string               `json:"health_detail,omitempty"`
	HealthErrorClass string               `json:"health_error_class,omitempty"`
	HealthRetryAfter int64                `json:"health_retry_after,omitempty"`
	HealthCheckedAt  int64                `json:"health_checked_at,omitempty"`
	CreatedAt        int64                `json:"created_at"`
	UpdatedAt        int64                `json:"updated_at"`
}

// AgentRuntimeBinding declares which workspace execution adapters an agent
// identity may run on and which one is currently active. Once bound, executions
// must use the active adapter; switching runtimes is an explicit, versioned,
// audited human governance command.
type AgentRuntimeBinding struct {
	WorkspaceID     string   `json:"workspace_id"`
	AgentID         string   `json:"agent_id"`
	ActiveAdapterID string   `json:"active_adapter_id,omitempty"`
	AllowedAdapters []string `json:"allowed_adapters"`
	Version         int64    `json:"version"`
	UpdatedBy       string   `json:"updated_by,omitempty"`
	UpdatedAt       int64    `json:"updated_at"`
}

type BindAgentRuntimeInput struct {
	AllowedAdapters []string `json:"allowed_adapters"`
	ActiveAdapterID string   `json:"active_adapter_id,omitempty"`
	Version         int64    `json:"version"`
	Reason          string   `json:"reason,omitempty"`
}

type SwitchAgentRuntimeInput struct {
	AdapterID string `json:"adapter_id"`
	Version   int64  `json:"version"`
	Reason    string `json:"reason"`
}

type ExecutionState string

const (
	ExecutionRunning        ExecutionState = "running"
	ExecutionSucceeded      ExecutionState = "succeeded"
	ExecutionFailed         ExecutionState = "failed"
	ExecutionCancelled      ExecutionState = "cancelled"
	ExecutionTimedOut       ExecutionState = "timed_out"
	ExecutionQuotaExhausted ExecutionState = "quota_exhausted"
	ExecutionAuthRequired   ExecutionState = "auth_required"
)

// ExecutionRequest launches one bounded synchronous command through a
// registered adapter. Argv[0] must be one of the adapter's declared programs;
// no shell string, environment map or working directory is accepted.
type ExecutionRequest struct {
	Version        int64    `json:"version"`
	LeaseID        string   `json:"lease_id"`
	AdapterID      string   `json:"adapter_id"`
	Argv           []string `json:"argv"`
	TimeoutSeconds int64    `json:"timeout_seconds"`
	MaxOutputBytes int64    `json:"max_output_bytes"`
}

// CancelExecution is accepted from the lease-owning mock or from a human with
// workspace write permission. A human force-cancel still does not change the
// task state; it only interrupts the named local execution.
type CancelExecution struct {
	LeaseID string `json:"lease_id"`
}

type Execution struct {
	TerminationUnconfirmed bool           `json:"termination_unconfirmed,omitempty"`
	ID                     string         `json:"id"`
	WorkspaceID            string         `json:"workspace_id"`
	ProjectID              string         `json:"project_id"`
	TaskID                 string         `json:"task_id"`
	AdapterID              string         `json:"adapter_id"`
	State                  ExecutionState `json:"state"`
	ExitCode               int            `json:"exit_code"`
	Output                 string         `json:"output"`
	OutputTruncated        bool           `json:"output_truncated"`
	DurationMS             int64          `json:"duration_ms"`
	Error                  string         `json:"error,omitempty"`
	ErrorClass             string         `json:"error_class,omitempty"`
	RetryAfter             int64          `json:"retry_after,omitempty"`
	Usage                  *CLIUsage      `json:"usage,omitempty"`
	RequestedBy            string         `json:"requested_by"`
	CreatedAt              int64          `json:"created_at"`
	StartedAt              int64          `json:"started_at"`
	FinishedAt             int64          `json:"finished_at,omitempty"`
}

// ExecutionPage is a bounded page of execution history. CreatedAt is only
// second-granular, so NextAfter is the execution id of the last returned row:
// the next request resolves that id back to its creation second and continues
// with (created_at, id), which cannot silently skip tied rows.
type ExecutionPage struct {
	Executions []Execution `json:"executions"`
	NextAfter  string      `json:"next_after,omitempty"`
	Truncated  bool        `json:"truncated,omitempty"`
}

const (
	maxAdapterPrograms   = 16
	maxAdapterVersionLen = 100
	maxArgvElements      = 32
	maxArgvElementBytes  = 1024
	maxArgvTotalBytes    = 8192
	maxExecutionTimeout  = 120 * time.Second
	maxExecutionOutput   = 64 << 10
	// Memory quota bounds for the local process tree. The floor keeps the cap
	// above any realistic runtime floor; the ceiling keeps one adapter from
	// claiming the whole machine.
	minAdapterMemoryLimitBytes = 16 << 20
	maxAdapterMemoryLimitBytes = 8 << 30
	minExecutionOutput         = 1024
	maxAdapterHealthDetail     = 500
	maxAdapterHealthAge        = 5 * time.Minute
	maxExecutionErrorMessage   = 300
)

// normalizeAdapter validates and canonicalizes a registration. The returned
// JSON blobs are what the database stores; both are free of credential
// material by construction.
func normalizeAdapter(in NewAdapter) (NewAdapter, string, string, error) {
	cliContract, err := normalizeCLIContract(in.CLI)
	if err != nil {
		return NewAdapter{}, "", "", err
	}
	normalized := NewAdapter{
		ID:                         strings.TrimSpace(in.ID),
		Kind:                       AdapterKind(strings.TrimSpace(string(in.Kind))),
		Version:                    strings.TrimSpace(in.Version),
		Capabilities:               in.Capabilities,
		CredentialRef:              strings.TrimSpace(in.CredentialRef),
		SubscriptionID:             strings.TrimSpace(in.SubscriptionID),
		SubscriptionMaxConcurrency: in.SubscriptionMaxConcurrency,
		CLI:                        cliContract,
	}
	if !validID(normalized.ID) || !validText(normalized.Version, maxAdapterVersionLen) || strings.ContainsRune(normalized.Version, 0) {
		return NewAdapter{}, "", "", ErrInvalid
	}
	if normalized.SubscriptionID != "" && !validID(normalized.SubscriptionID) {
		return NewAdapter{}, "", "", ErrInvalid
	}
	if normalized.SubscriptionMaxConcurrency < 0 || normalized.SubscriptionMaxConcurrency > 8 {
		return NewAdapter{}, "", "", ErrInvalid
	}
	if normalized.SubscriptionMaxConcurrency > 0 && normalized.SubscriptionID == "" {
		return NewAdapter{}, "", "", ErrInvalid
	}
	if normalized.Capabilities.Streaming || normalized.Capabilities.Resumable {
		return NewAdapter{}, "", "", ErrUnsupported
	}
	if normalized.Capabilities.FileSystem != "workspace" {
		return NewAdapter{}, "", "", ErrInvalid
	}
	if normalized.Capabilities.MaxConcurrency < 1 || normalized.Capabilities.MaxConcurrency > 8 {
		return NewAdapter{}, "", "", ErrInvalid
	}
	if normalized.Capabilities.QueueDepth < 0 || normalized.Capabilities.QueueDepth > 8 {
		return NewAdapter{}, "", "", ErrInvalid
	}
	switch normalized.Kind {
	case AdapterLocal:
		if in.Local == nil || in.SSH != nil || in.Remote != nil || normalized.CredentialRef != "" || normalized.Capabilities.Network {
			return NewAdapter{}, "", "", ErrInvalid
		}
		root := filepath.Clean(strings.TrimSpace(in.Local.Root))
		if !filepath.IsAbs(root) || filepath.Dir(root) == root || strings.ContainsRune(root, 0) {
			return NewAdapter{}, "", "", ErrInvalid
		}
		// Reject a root that resolves to a volume root. Otherwise a symlink to
		// the filesystem root would turn every absolute program into an
		// apparently contained path.
		resolvedRoot, err := filepath.EvalSymlinks(root)
		if err != nil || filepath.Dir(resolvedRoot) == resolvedRoot {
			return NewAdapter{}, "", "", ErrInvalid
		}
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			return NewAdapter{}, "", "", ErrInvalid
		}
		programs, err := normalizePaths(in.Local.Programs, root, filepath.IsAbs, filepath.Clean)
		if err != nil {
			return NewAdapter{}, "", "", err
		}
		// The quota must be either absent or inside the enforceable band, and
		// a platform without deterministic attachment rejects it outright
		// instead of running an unbounded tree.
		if in.Local.MemoryLimitBytes < 0 || in.Local.MemoryLimitBytes > maxAdapterMemoryLimitBytes {
			return NewAdapter{}, "", "", ErrInvalid
		}
		if in.Local.MemoryLimitBytes != 0 && in.Local.MemoryLimitBytes < minAdapterMemoryLimitBytes {
			return NewAdapter{}, "", "", ErrInvalid
		}
		if in.Local.MemoryLimitBytes != 0 && runtime.GOOS != "windows" {
			return NewAdapter{}, "", "", ErrUnsupported
		}
		if in.Local.CpuRatePercent < 0 || in.Local.CpuRatePercent > 100 {
			return NewAdapter{}, "", "", ErrInvalid
		}
		if in.Local.CpuRatePercent != 0 && runtime.GOOS != "windows" {
			return NewAdapter{}, "", "", ErrUnsupported
		}
		var runtimeHome string
		if strings.TrimSpace(in.Local.RuntimeHome) != "" {
			runtimeHome, err = validateRuntimeHome(root, in.Local.RuntimeHome, "")
			if err != nil {
				return NewAdapter{}, "", "", err
			}
		}
		isolation, err := normalizeOSIsolation(in.Local.Isolation)
		if err != nil {
			return NewAdapter{}, "", "", err
		}
		normalized.Local = &LocalAdapterConfig{Root: root, ResolvedRoot: resolvedRoot, Programs: programs, MemoryLimitBytes: in.Local.MemoryLimitBytes, CpuRatePercent: in.Local.CpuRatePercent, RuntimeHome: runtimeHome, Isolation: isolation}
	case AdapterSSH:
		if in.SSH == nil || in.Local != nil || in.Remote != nil || !validID(normalized.CredentialRef) {
			return NewAdapter{}, "", "", ErrInvalid
		}
		host := strings.TrimSpace(in.SSH.Host)
		if !validHost(host) {
			return NewAdapter{}, "", "", ErrInvalid
		}
		port := in.SSH.Port
		if port == 0 {
			port = 22
		}
		if port < 1 || port > 65535 {
			return NewAdapter{}, "", "", ErrInvalid
		}
		user := strings.TrimSpace(in.SSH.User)
		if !validRemoteUser(user) {
			return NewAdapter{}, "", "", ErrInvalid
		}
		fingerprint := strings.TrimSpace(in.SSH.HostKeySHA256)
		if !validHostKeyFingerprint(fingerprint) {
			return NewAdapter{}, "", "", ErrInvalid
		}
		remoteDir := path.Clean(strings.TrimSpace(in.SSH.RemoteDir))
		if !path.IsAbs(remoteDir) || remoteDir == "/" || strings.ContainsRune(remoteDir, 0) {
			return NewAdapter{}, "", "", ErrInvalid
		}
		programs, err := normalizePaths(in.SSH.Programs, "", path.IsAbs, path.Clean)
		if err != nil {
			return NewAdapter{}, "", "", err
		}
		normalized.SSH = &SSHAdapterConfig{Host: host, Port: port, User: user, HostKeySHA256: fingerprint, RemoteDir: remoteDir, Programs: programs}
	case AdapterRemote:
		if in.Remote == nil || in.Local != nil || in.SSH != nil || !validID(normalized.CredentialRef) || !normalized.Capabilities.Network {
			return NewAdapter{}, "", "", ErrInvalid
		}
		endpoint, err := normalizeRemoteEndpoint(in.Remote.Endpoint)
		if err != nil {
			return NewAdapter{}, "", "", err
		}
		pinned := strings.TrimSpace(in.Remote.TLSSPKISHA256)
		if !validSPKIFingerprint(pinned) {
			return NewAdapter{}, "", "", ErrInvalid
		}
		programs, err := normalizePaths(in.Remote.Programs, "", path.IsAbs, path.Clean)
		if err != nil {
			return NewAdapter{}, "", "", err
		}
		normalized.Remote = &RemoteAdapterConfig{Endpoint: endpoint, TLSSPKISHA256: pinned, Programs: programs}
	default:
		return NewAdapter{}, "", "", ErrUnsupported
	}
	if err := validateAdapterSecurityPaths(normalized, ""); err != nil {
		return NewAdapter{}, "", "", err
	}
	if cliContract != nil && cliContract.Program != "" {
		var programs []string
		switch normalized.Kind {
		case AdapterLocal:
			programs = normalized.Local.Programs
		case AdapterSSH:
			programs = normalized.SSH.Programs
		case AdapterRemote:
			programs = normalized.Remote.Programs
		}
		declared := false
		for _, program := range programs {
			if program == cliContract.Program {
				declared = true
				break
			}
		}
		if !declared {
			return NewAdapter{}, "", "", ErrInvalid
		}
	}
	capabilities, err := json.Marshal(normalized.Capabilities)
	if err != nil {
		return NewAdapter{}, "", "", err
	}
	config, err := json.Marshal(struct {
		Local  *LocalAdapterConfig  `json:"local,omitempty"`
		SSH    *SSHAdapterConfig    `json:"ssh,omitempty"`
		Remote *RemoteAdapterConfig `json:"remote,omitempty"`
		CLI    *CLIAdapterContract  `json:"cli,omitempty"`
	}{normalized.Local, normalized.SSH, normalized.Remote, normalized.CLI})
	if err != nil {
		return NewAdapter{}, "", "", err
	}
	return normalized, string(capabilities), string(config), nil
}

// normalizePaths canonicalizes an allowlist. Local programs must remain
// lexically inside the workspace root; SSH programs must be absolute remote
// paths. The root check is repeated after symlink resolution at execution time.
func normalizePaths(values []string, root string, isAbs func(string) bool, clean func(string) string) ([]string, error) {
	if len(values) == 0 || len(values) > maxAdapterPrograms {
		return nil, ErrInvalid
	}
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, raw := range values {
		value := clean(strings.TrimSpace(raw))
		if !isAbs(value) || value == "/" || strings.ContainsRune(value, 0) || seen[value] {
			return nil, ErrInvalid
		}
		if root != "" {
			relative, err := filepath.Rel(root, value)
			if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
				return nil, ErrInvalid
			}
		}
		seen[value] = true
		result = append(result, value)
	}
	return result, nil
}

// normalizeRemoteEndpoint accepts only an HTTPS origin with an optional path
// prefix. Userinfo, query strings and fragments are rejected so credentials can
// never travel in a URL that might be logged.
func normalizeRemoteEndpoint(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" || len(value) > 300 || strings.ContainsRune(value, 0) {
		return "", ErrInvalid
	}
	if !validHost(parsed.Hostname()) {
		return "", ErrInvalid
	}
	parsed.Path = strings.TrimSuffix(parsed.Path, "/")
	return parsed.String(), nil
}

func validSPKIFingerprint(value string) bool {
	digest, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(value))
	return err == nil && len(digest) == 32
}

func validHost(value string) bool {
	if len(value) == 0 || len(value) > 255 {
		return false
	}
	for _, c := range value {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_' || c == ':' || c == '[' || c == ']' {
			continue
		}
		return false
	}
	return true
}

func validRemoteUser(value string) bool {
	if len(value) == 0 || len(value) > 64 {
		return false
	}
	switch strings.ToLower(value) {
	case "root", "administrator", "system":
		return false
	}
	for _, c := range value {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

func normalizeOSIsolation(in *OSIsolationConfig) (*OSIsolationConfig, error) {
	if in == nil {
		return nil, nil
	}
	mode := OSIsolationMode(strings.TrimSpace(string(in.Mode)))
	if mode == "" {
		mode = IsolationProcessHome
	}
	image := strings.TrimSpace(in.ContainerImage)
	switch mode {
	case IsolationProcessHome:
		if in.RunAsUID != 0 || in.RunAsGID != 0 || image != "" || in.ReadOnlyRootFS || in.DropAllCapabilities {
			return nil, ErrInvalid
		}
		return &OSIsolationConfig{Mode: IsolationProcessHome}, nil
	case IsolationOSUser:
		if in.RunAsUID <= 0 || in.RunAsGID <= 0 || image != "" || in.ReadOnlyRootFS || in.DropAllCapabilities {
			return nil, ErrInvalid
		}
		if runtime.GOOS == "windows" {
			return nil, ErrUnsupported
		}
		return &OSIsolationConfig{
			Mode:     IsolationOSUser,
			RunAsUID: in.RunAsUID,
			RunAsGID: in.RunAsGID,
		}, nil
	case IsolationContainer:
		if !validContainerImage(image) || !in.ReadOnlyRootFS || !in.DropAllCapabilities ||
			in.RunAsUID < 0 || in.RunAsGID < 0 ||
			(in.RunAsUID == 0) != (in.RunAsGID == 0) {
			return nil, ErrInvalid
		}
		uid, gid := in.RunAsUID, in.RunAsGID
		if uid == 0 && gid == 0 {
			uid, gid = 65534, 65534
		}
		return &OSIsolationConfig{
			Mode:                IsolationContainer,
			ContainerImage:      image,
			RunAsUID:            uid,
			RunAsGID:            gid,
			ReadOnlyRootFS:      true,
			DropAllCapabilities: true,
		}, nil
	default:
		return nil, ErrInvalid
	}
}

func validContainerImage(image string) bool {
	if len(image) == 0 || len(image) > 256 {
		return false
	}
	for _, c := range image {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_' || c == '/' || c == ':' || c == '@' {
			continue
		}
		return false
	}
	return true
}

// validHostKeyFingerprint accepts exactly the OpenSSH SHA256 form emitted by
// ssh.FingerprintSHA256: "SHA256:" followed by unpadded base64 of a digest.
func validHostKeyFingerprint(value string) bool {
	if !strings.HasPrefix(value, "SHA256:") || len(value) > 100 {
		return false
	}
	digest, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(value, "SHA256:"))
	return err == nil && len(digest) == 32
}

// adapterPlan is the validated runtime view of a registered adapter.
type adapterPlan struct {
	kind          AdapterKind
	local         *LocalAdapterConfig
	ssh           *SSHAdapterConfig
	remote        *RemoteAdapterConfig
	credentialRef string
	network       bool
	programs      map[string]bool
}

func planAdapter(adapter Adapter) (adapterPlan, error) {
	plan := adapterPlan{kind: adapter.Kind, programs: make(map[string]bool), credentialRef: adapter.CredentialRef, network: adapter.Capabilities.Network}
	switch adapter.Kind {
	case AdapterLocal:
		if adapter.Local == nil || adapter.SSH != nil || adapter.Remote != nil {
			return adapterPlan{}, ErrInvalid
		}
		plan.local = adapter.Local
		for _, program := range adapter.Local.Programs {
			plan.programs[program] = true
		}
	case AdapterSSH:
		if adapter.SSH == nil || adapter.Local != nil || adapter.Remote != nil {
			return adapterPlan{}, ErrInvalid
		}
		plan.ssh = adapter.SSH
		for _, program := range adapter.SSH.Programs {
			plan.programs[program] = true
		}
	case AdapterRemote:
		if adapter.Remote == nil || adapter.Local != nil || adapter.SSH != nil {
			return adapterPlan{}, ErrInvalid
		}
		plan.remote = adapter.Remote
		for _, program := range adapter.Remote.Programs {
			plan.programs[program] = true
		}
	default:
		return adapterPlan{}, ErrUnsupported
	}
	if len(plan.programs) == 0 {
		return adapterPlan{}, ErrInvalid
	}
	return plan, nil
}

// normalizeExecutionRequest bounds every caller-controlled input before any
// database or process work. Defaults are fixed, never derived from the caller.
func normalizeExecutionRequest(in ExecutionRequest) (ExecutionRequest, time.Duration, int64, error) {
	out := ExecutionRequest{
		Version:        in.Version,
		LeaseID:        strings.TrimSpace(in.LeaseID),
		AdapterID:      strings.TrimSpace(in.AdapterID),
		Argv:           in.Argv,
		TimeoutSeconds: in.TimeoutSeconds,
		MaxOutputBytes: in.MaxOutputBytes,
	}
	if out.Version <= 0 || !validID(out.LeaseID) || !validID(out.AdapterID) {
		return ExecutionRequest{}, 0, 0, ErrInvalid
	}
	if len(out.Argv) == 0 || len(out.Argv) > maxArgvElements {
		return ExecutionRequest{}, 0, 0, ErrInvalid
	}
	total := 0
	for _, argument := range out.Argv {
		if argument == "" || len(argument) > maxArgvElementBytes || strings.ContainsRune(argument, 0) {
			return ExecutionRequest{}, 0, 0, ErrInvalid
		}
		total += len(argument)
	}
	if total > maxArgvTotalBytes {
		return ExecutionRequest{}, 0, 0, ErrInvalid
	}
	timeout := 30 * time.Second
	if out.TimeoutSeconds != 0 {
		// Check before multiplying: time.Duration is int64 nanoseconds, so a
		// huge second count can overflow into the accepted range.
		if out.TimeoutSeconds < 1 || out.TimeoutSeconds > int64(maxExecutionTimeout/time.Second) {
			return ExecutionRequest{}, 0, 0, ErrInvalid
		}
		timeout = time.Duration(out.TimeoutSeconds) * time.Second
	}
	if out.MaxOutputBytes == 0 {
		out.MaxOutputBytes = 16 << 10
	}
	if out.MaxOutputBytes < minExecutionOutput || out.MaxOutputBytes > maxExecutionOutput {
		return ExecutionRequest{}, 0, 0, ErrInvalid
	}
	return out, timeout, out.MaxOutputBytes, nil
}

func boundedError(err error) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	if len(message) > maxExecutionErrorMessage {
		message = message[:maxExecutionErrorMessage]
	}
	return message
}

func healthDetail(value string) string {
	if len(value) > maxAdapterHealthDetail {
		return value[:maxAdapterHealthDetail]
	}
	return value
}
