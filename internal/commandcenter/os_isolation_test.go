// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOSIsolationValidationRejectsRootAndWeakContainerConfig(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	prog := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), prog)

	cases := []struct {
		name string
		in   NewAdapter
		want error
	}{
		{
			name: "os_user_rejects_uid_zero",
			in: NewAdapter{
				ID:           "a-uid-zero",
				Kind:         AdapterLocal,
				Version:      "1",
				Capabilities: localCapabilities(),
				Local: &LocalAdapterConfig{
					Root:      root,
					Programs:  []string{prog},
					Isolation: &OSIsolationConfig{Mode: IsolationOSUser, RunAsUID: 0, RunAsGID: 1000},
				},
			},
			want: ErrInvalid,
		},
		{
			name: "os_user_rejects_gid_zero",
			in: NewAdapter{
				ID:           "a-gid-zero",
				Kind:         AdapterLocal,
				Version:      "1",
				Capabilities: localCapabilities(),
				Local: &LocalAdapterConfig{
					Root:      root,
					Programs:  []string{prog},
					Isolation: &OSIsolationConfig{Mode: IsolationOSUser, RunAsUID: 1000, RunAsGID: 0},
				},
			},
			want: ErrInvalid,
		},
		{
			name: "container_requires_readonly_and_drop_caps",
			in: NewAdapter{
				ID:           "a-weak-ctr",
				Kind:         AdapterLocal,
				Version:      "1",
				Capabilities: localCapabilities(),
				Local: &LocalAdapterConfig{
					Root:     root,
					Programs: []string{prog},
					Isolation: &OSIsolationConfig{
						Mode:           IsolationContainer,
						ContainerImage: "ghcr.io/openagent/runner:1.0",
						ReadOnlyRootFS: false,
					},
				},
			},
			want: ErrInvalid,
		},
		{
			name: "container_rejects_shell_chars_in_image",
			in: NewAdapter{
				ID:           "a-bad-img",
				Kind:         AdapterLocal,
				Version:      "1",
				Capabilities: localCapabilities(),
				Local: &LocalAdapterConfig{
					Root:     root,
					Programs: []string{prog},
					Isolation: &OSIsolationConfig{
						Mode:                IsolationContainer,
						ContainerImage:      "alpine;rm -rf /",
						ReadOnlyRootFS:      true,
						DropAllCapabilities: true,
					},
				},
			},
			want: ErrInvalid,
		},
		{
			name: "ssh_rejects_root_user",
			in: NewAdapter{
				ID:            "a-ssh-root",
				Kind:          AdapterSSH,
				Version:       "1",
				CredentialRef: "ssh-key-1",
				Capabilities:  AdapterCapabilities{FileSystem: "workspace", Network: true},
				SSH: &SSHAdapterConfig{
					Host:          "10.0.0.2",
					Port:          22,
					User:          "root",
					HostKeySHA256: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
					RemoteDir:     "/srv/agent",
					Programs:      []string{"/srv/agent/helper"},
				},
			},
			want: ErrInvalid,
		},
		{
			name: "ssh_rejects_administrator_user",
			in: NewAdapter{
				ID:            "a-ssh-admin",
				Kind:          AdapterSSH,
				Version:       "1",
				CredentialRef: "ssh-key-1",
				Capabilities:  AdapterCapabilities{FileSystem: "workspace", Network: true},
				SSH: &SSHAdapterConfig{
					Host:          "10.0.0.2",
					Port:          22,
					User:          "Administrator",
					HostKeySHA256: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
					RemoteDir:     "/srv/agent",
					Programs:      []string{"/srv/agent/helper"},
				},
			},
			want: ErrInvalid,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.RegisterAdapter(ctx, operator, "k-"+tc.name, DefaultWorkspace, tc.in)
			if !errors.Is(err, tc.want) {
				t.Fatalf("RegisterAdapter(%s) error = %v, want %v", tc.name, err, tc.want)
			}
		})
	}
}

func TestOSIsolationFailsClosedOnUnsupportedPlatformOrUnconfiguredContainer(t *testing.T) {
	s := setup(t)
	root := t.TempDir()
	prog := filepath.Join(root, "helper"+executableSuffix())
	copyFile(t, helperProgram(t), prog)

	// Hardened container config must fail closed with ErrUnsupported when no container runtime is wired.
	_, err := s.RegisterAdapter(ctx, operator, "k-ctr", DefaultWorkspace, NewAdapter{
		ID:           "a-ctr",
		Kind:         AdapterLocal,
		Version:      "1",
		Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{
			Root:     root,
			Programs: []string{prog},
			Isolation: &OSIsolationConfig{
				Mode:                IsolationContainer,
				ContainerImage:      "ghcr.io/openagent/runner:1.0",
				ReadOnlyRootFS:      true,
				DropAllCapabilities: true,
			},
		},
	})
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("hardened container without runtime error = %v, want ErrUnsupported", err)
	}

	// os_user with valid non-zero UID/GID: ErrUnsupported on Windows, allowed on Unix.
	_, err = s.RegisterAdapter(ctx, operator, "k-osu", DefaultWorkspace, NewAdapter{
		ID:           "a-osu",
		Kind:         AdapterLocal,
		Version:      "1",
		Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{
			Root:      root,
			Programs:  []string{prog},
			Isolation: &OSIsolationConfig{Mode: IsolationOSUser, RunAsUID: 10001, RunAsGID: 10001},
		},
	})
	if runtime.GOOS == "windows" {
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("windows os_user error = %v, want ErrUnsupported", err)
		}
	} else if err != nil {
		t.Fatalf("unix os_user register error = %v", err)
	}

	// Direct execution path defense-in-depth: unvalidated OSUser/Container config fails closed.
	outcome := runLocalWithSecrets(ctx, &LocalAdapterConfig{
		Root:      root,
		Programs:  []string{prog},
		Isolation: &OSIsolationConfig{Mode: IsolationContainer, ContainerImage: "alpine:3.20", ReadOnlyRootFS: true, DropAllCapabilities: true},
	}, []string{prog, "echo", "hello"}, 4096, "")
	if outcome.State != ExecutionFailed || outcome.Error == "" {
		t.Fatalf("expected failed outcome for unconfigured container, got %+v", outcome)
	}

	// Explicit process_home isolation registers and executes normally.
	adapter, err := s.RegisterAdapter(ctx, operator, "k-ph", DefaultWorkspace, NewAdapter{
		ID:           "a-ph",
		Kind:         AdapterLocal,
		Version:      "1",
		Capabilities: localCapabilities(),
		Local: &LocalAdapterConfig{
			Root:      root,
			Programs:  []string{prog},
			Isolation: &OSIsolationConfig{Mode: IsolationProcessHome},
		},
	})
	if err != nil {
		t.Fatalf("process_home register error = %v", err)
	}
	if adapter.Local.Isolation == nil || adapter.Local.Isolation.Mode != IsolationProcessHome {
		t.Fatalf("expected process_home isolation, got %+v", adapter.Local.Isolation)
	}

	// Verify applyOSUserIsolation returns nil for process_home.
	if err := applyOSUserIsolation(&exec.Cmd{}, adapter.Local.Isolation); err != nil {
		t.Fatalf("applyOSUserIsolation(process_home) error = %v", err)
	}
}
