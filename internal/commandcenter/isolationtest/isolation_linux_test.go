// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux && !skipCi

package isolationtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/the-open-agent/openagent/internal/commandcenter"
	"github.com/the-open-agent/openagent/internal/testenv"
	"golang.org/x/crypto/ssh"
)

func openTestStore(t *testing.T, secrets commandcenter.SecretResolver) (*commandcenter.Store, commandcenter.Principal, commandcenter.Principal) {
	t.Helper()
	ctx := context.Background()
	operator := commandcenter.Principal{TenantID: "org-a", ActorID: "operator", Kind: commandcenter.Human}
	mock := commandcenter.Principal{TenantID: "org-a", ActorID: "mock-1", Kind: commandcenter.Mock}

	s, err := commandcenter.OpenWithSecrets(filepath.Join(t.TempDir(), "isolation.db"), secrets)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	if _, err := s.CreateOrganization(ctx, operator, "org", "Isolation test org"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, operator, "project", "demo", "Isolation demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAgent(ctx, operator, "agent", commandcenter.DefaultWorkspace, mock.ActorID, "Mock identity"); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterMock(ctx, operator, "mock-reg", "demo", mock.ActorID); err != nil {
		t.Fatal(err)
	}
	return s, operator, mock
}

func startTaskForTest(t *testing.T, s *commandcenter.Store, operator, mock commandcenter.Principal, taskID string) commandcenter.Task {
	t.Helper()
	ctx := context.Background()
	task, err := s.CreateTask(ctx, operator, "create-"+taskID, "demo", commandcenter.NewTask{
		ID:          taskID,
		Title:       "Real isolation test " + taskID,
		Objective:   "Verify real OS/container/SSH isolation",
		Acceptance:  "Assertions pass",
		Budget:      20,
		MaxAttempts: 2,
		Idempotent:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.Claim(ctx, mock, "claim-"+taskID, "demo", task.ID, commandcenter.Claim{
		Version:      task.Version,
		LeaseSeconds: 120,
	})
	if err != nil {
		t.Fatal(err)
	}
	started, err := s.Start(ctx, mock, "start-"+taskID, "demo", task.ID, commandcenter.LeaseCommand{
		Version: claimed.Version,
		LeaseID: claimed.LeaseID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return started
}

func waitForRunningExecution(t *testing.T, s *commandcenter.Store, operator commandcenter.Principal, taskID string) commandcenter.Execution {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		items, err := s.Executions(ctx, operator, "demo", taskID)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if item.State == commandcenter.ExecutionRunning {
				return item
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for ExecutionRunning on task %s", taskID)
	return commandcenter.Execution{}
}

func buildStaticLinuxBinary(t *testing.T, outPath, source string) {
	t.Helper()
	srcDir := t.TempDir()
	srcPath := filepath.Join(srcDir, "main.go")
	if err := os.WriteFile(srcPath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", outPath, srcPath)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile static helper: %v\n%s", err, out)
	}
	if err := os.Chmod(outPath, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestRealDockerContainerIsolationAndCancellation(t *testing.T) {
	dockerPath := testenv.RequireBinary(t, "docker")
	absDocker, err := filepath.Abs(dockerPath)
	if err != nil {
		t.Fatal(err)
	}
	pingCtx, cancelPing := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelPing()
	if out, err := exec.CommandContext(pingCtx, absDocker, "info", "--format", "{{.ServerVersion}}").CombinedOutput(); err != nil {
		t.Skipf("Docker daemon is not reachable (%v): %s", err, strings.TrimSpace(string(out)))
	}

	// Build a minimal FROM scratch OCI image locally with zero network pulls.
	imgDir := t.TempDir()
	for _, sub := range []string{"tmp", "workspace", "home/runner"} {
		dir := filepath.Join(imgDir, "rootfs", sub)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".keep"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dockerfile := "FROM scratch\nCOPY rootfs/ /\n"
	if err := os.WriteFile(filepath.Join(imgDir, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	imageTag := fmt.Sprintf("openagent-cc-isolation-test:%d", time.Now().UnixNano())
	buildCmd := exec.Command(absDocker, "build", "-t", imageTag, imgDir)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("docker build scratch image: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command(absDocker, "rmi", "-f", imageTag).Run()
	})

	root, err := os.MkdirTemp("", "cc-docker-ws-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(root, "work")
	if err := os.MkdirAll(workDir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(workDir, 0o777); err != nil {
		t.Fatal(err)
	}

	prog := filepath.Join(root, "helper")
	buildStaticLinuxBinary(t, prog, `package main

import (
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "probe":
		roErr := os.WriteFile("/cc-ro-probe", []byte("x"), 0o600)
		statusBytes, _ := os.ReadFile("/proc/self/status")
		var capEff, noNewPrivs string
		for _, line := range strings.Split(string(statusBytes), "\n") {
			if strings.HasPrefix(line, "CapEff:") {
				capEff = strings.TrimSpace(strings.TrimPrefix(line, "CapEff:"))
			} else if strings.HasPrefix(line, "NoNewPrivs:") {
				noNewPrivs = strings.TrimSpace(strings.TrimPrefix(line, "NoNewPrivs:"))
			}
		}
		ifaces, _ := net.Interfaces()
		nonLoopback := 0
		for _, iface := range ifaces {
			if iface.Flags&net.FlagLoopback == 0 {
				nonLoopback++
			}
		}
		homeCacheErr := os.WriteFile("/home/runner/.cache/cc-probe.txt", []byte("ok"), 0o600)
		fmt.Printf("UID=%d GID=%d\n", os.Getuid(), os.Getgid())
		fmt.Printf("RO_ROOTFS_ERR=%v\n", roErr != nil)
		fmt.Printf("CAP_EFF=%s\n", capEff)
		fmt.Printf("NO_NEW_PRIVS=%s\n", noNewPrivs)
		fmt.Printf("NON_LO_IFACES=%d\n", nonLoopback)
		fmt.Printf("HOME=%s\n", os.Getenv("HOME"))
		fmt.Printf("HOME_CACHE_WRITABLE=%v\n", homeCacheErr == nil)
		fmt.Printf("LEAK=%s\n", os.Getenv("HOST_SECRET_SHOULD_NOT_LEAK"))
	case "sleep":
		if len(os.Args) < 3 {
			os.Exit(2)
		}
		tmp := os.Args[2] + ".tmp"
		if err := os.WriteFile(tmp, []byte("started"), 0o644); err != nil {
			os.Exit(3)
		}
		if err := os.Rename(tmp, os.Args[2]); err != nil {
			os.Exit(4)
		}
		time.Sleep(60 * time.Second)
	default:
		os.Exit(2)
	}
}
`)

	s, operator, mock := openTestStore(t, nil)
	if err := s.SetContainerRuntime(commandcenter.ContainerRuntimeConfig{Binary: absDocker}); err != nil {
		t.Fatalf("SetContainerRuntime: %v", err)
	}

	ctx := context.Background()
	adp, err := s.RegisterAdapter(ctx, operator, "reg-docker", commandcenter.DefaultWorkspace, commandcenter.NewAdapter{
		ID:      "docker-isolated",
		Kind:    commandcenter.AdapterLocal,
		Version: "1.0.0",
		Capabilities: commandcenter.AdapterCapabilities{
			FileSystem:     "workspace",
			Network:        false,
			MaxConcurrency: 1,
		},
		Local: &commandcenter.LocalAdapterConfig{
			Root:             root,
			Programs:         []string{prog},
			MemoryLimitBytes: 128 << 20,
			CpuRatePercent:   50,
			Isolation: &commandcenter.OSIsolationConfig{
				Mode:                commandcenter.IsolationContainer,
				ContainerImage:      imageTag,
				ReadOnlyRootFS:      true,
				DropAllCapabilities: true,
				RunAsUID:            65534,
				RunAsGID:            65534,
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterAdapter(docker): %v", err)
	}
	probed, err := s.CheckAdapterHealth(ctx, operator, "probe-docker", commandcenter.DefaultWorkspace, adp.ID)
	if err != nil || probed.Health != commandcenter.HealthHealthy {
		t.Fatalf("CheckAdapterHealth(docker) err=%v adapter=%+v", err, probed)
	}

	t.Setenv("HOST_SECRET_SHOULD_NOT_LEAK", "top-secret-host-token")
	probeTask := startTaskForTest(t, s, operator, mock, "docker-probe")
	probeExec, err := s.Execute(ctx, mock, "exec-docker-probe", "demo", probeTask.ID, commandcenter.ExecutionRequest{
		Version:        probeTask.Version,
		LeaseID:        probeTask.LeaseID,
		AdapterID:      adp.ID,
		Argv:           []string{prog, "probe"},
		TimeoutSeconds: 20,
	})
	if err != nil || probeExec.State != commandcenter.ExecutionSucceeded {
		t.Fatalf("Execute(docker probe) err=%v exec=%+v", err, probeExec)
	}
	for _, want := range []string{
		"UID=65534 GID=65534",
		"RO_ROOTFS_ERR=true",
		"CAP_EFF=0000000000000000",
		"NO_NEW_PRIVS=1",
		"NON_LO_IFACES=0",
		"HOME=/home/runner",
		"HOME_CACHE_WRITABLE=true",
		"LEAK=\n",
	} {
		if !strings.Contains(probeExec.Output, want) {
			t.Fatalf("docker probe output missing %q:\n%s", want, probeExec.Output)
		}
	}
	if strings.Contains(probeExec.Output, "top-secret-host-token") {
		t.Fatalf("host secret leaked into docker container: %s", probeExec.Output)
	}

	cancelTask := startTaskForTest(t, s, operator, mock, "docker-cancel")
	type execResult struct {
		ex  commandcenter.Execution
		err error
	}
	done := make(chan execResult, 1)
	go func() {
		ex, execErr := s.Execute(ctx, mock, "exec-docker-cancel", "demo", cancelTask.ID, commandcenter.ExecutionRequest{
			Version:        cancelTask.Version,
			LeaseID:        cancelTask.LeaseID,
			AdapterID:      adp.ID,
			Argv:           []string{prog, "sleep", "/workspace/work/started"},
			TimeoutSeconds: 30,
		})
		done <- execResult{ex: ex, err: execErr}
	}()

	running := waitForRunningExecution(t, s, operator, cancelTask.ID)
	markerHost := filepath.Join(workDir, "started")
	for deadline := time.Now().Add(10 * time.Second); ; {
		if _, err := os.Stat(markerHost); err == nil {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("container workload never wrote %s", markerHost)
		}
		time.Sleep(25 * time.Millisecond)
	}

	if _, err := s.CancelExecution(ctx, operator, "cancel-docker", "demo", cancelTask.ID, running.ID, commandcenter.CancelExecution{}); err != nil {
		t.Fatalf("CancelExecution(docker): %v", err)
	}
	res := <-done
	if res.err != nil {
		t.Fatalf("Execute(docker cancel) err=%v", res.err)
	}
	if res.ex.State != commandcenter.ExecutionCancelled || !res.ex.TerminationUnconfirmed {
		t.Fatalf("expected cancelled with termination_unconfirmed=true, got %+v", res.ex)
	}

	sum := sha256.Sum256([]byte(res.ex.ID))
	containerName := "cc-exec-" + hex.EncodeToString(sum[:12])
	t.Cleanup(func() {
		_ = exec.Command(absDocker, "rm", "-f", containerName).Run()
	})
	if out, inspectErr := exec.Command(absDocker, "inspect", containerName).CombinedOutput(); inspectErr == nil {
		t.Fatalf("expected docker container %s to be force-removed after cancellation, inspect succeeded:\n%s", containerName, out)
	}

	if _, busyErr := s.Execute(ctx, mock, "exec-docker-blocked", "demo", cancelTask.ID, commandcenter.ExecutionRequest{
		Version:        cancelTask.Version,
		LeaseID:        cancelTask.LeaseID,
		AdapterID:      adp.ID,
		Argv:           []string{prog, "probe"},
		TimeoutSeconds: 20,
	}); !errors.Is(busyErr, commandcenter.ErrBusy) {
		t.Fatalf("expected ErrBusy while docker termination unconfirmed, got %v", busyErr)
	}
	confirmed, err := s.CancelExecution(ctx, operator, "confirm-docker", "demo", cancelTask.ID, res.ex.ID, commandcenter.CancelExecution{})
	if err != nil {
		t.Fatalf("CancelExecution(confirm docker): %v", err)
	}
	if confirmed.TerminationUnconfirmed {
		t.Fatalf("expected CancelExecution to confirm docker container removal, got %+v", confirmed)
	}
	afterConfirm, err := s.Execute(ctx, mock, "exec-docker-after-confirm", "demo", cancelTask.ID, commandcenter.ExecutionRequest{
		Version:        cancelTask.Version,
		LeaseID:        cancelTask.LeaseID,
		AdapterID:      adp.ID,
		Argv:           []string{prog, "probe"},
		TimeoutSeconds: 20,
	})
	if err != nil || afterConfirm.State != commandcenter.ExecutionSucceeded || afterConfirm.TerminationUnconfirmed {
		t.Fatalf("expected execution after docker termination confirmation to succeed, err=%v exec=%+v", err, afterConfirm)
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func findSSHD(t *testing.T) string {
	t.Helper()
	if info, err := os.Stat("/usr/sbin/sshd"); err == nil && !info.IsDir() {
		return "/usr/sbin/sshd"
	}
	if p, err := exec.LookPath("sshd"); err == nil {
		return p
	}
	t.Skip("sshd is not installed; skipping real OpenSSH integration test")
	return ""
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestRealOpenSSHUserCertAndProcessGroupCancellation(t *testing.T) {
	sshdPath := findSSHD(t)
	curUser, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getuid() == 0 || strings.EqualFold(curUser.Username, "root") || strings.EqualFold(curUser.Username, "administrator") {
		t.Skip("real sshd integration test requires a non-root OS user")
	}

	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	hostBlock, err := ssh.MarshalPrivateKey(hostPriv, "")
	if err != nil {
		t.Fatal(err)
	}
	hostKeyPEM := pem.EncodeToMemory(hostBlock)

	_, caPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caSigner, err := ssh.NewSignerFromKey(caPriv)
	if err != nil {
		t.Fatal(err)
	}

	_, userPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	userSigner, err := ssh.NewSignerFromKey(userPriv)
	if err != nil {
		t.Fatal(err)
	}
	userBlock, err := ssh.MarshalPrivateKey(userPriv, "")
	if err != nil {
		t.Fatal(err)
	}
	userKeyPEM := pem.EncodeToMemory(userBlock)

	now := time.Now().UTC()
	cert := &ssh.Certificate{
		Key:             userSigner.PublicKey(),
		Serial:          1,
		CertType:        ssh.UserCert,
		KeyId:           "cc-linux-isolation",
		ValidPrincipals: []string{curUser.Username},
		ValidAfter:      uint64(now.Add(-time.Minute).Unix()),
		ValidBefore:     uint64(now.Add(time.Hour).Unix()),
		Permissions: ssh.Permissions{
			Extensions: map[string]string{
				"permit-pty": "",
			},
		},
	}
	if err := cert.SignCert(rand.Reader, caSigner); err != nil {
		t.Fatal(err)
	}
	certBytes := ssh.MarshalAuthorizedKey(cert)

	sshdDir := t.TempDir()
	hostKeyPath := filepath.Join(sshdDir, "host_ed25519_key")
	if err := os.WriteFile(hostKeyPath, hostKeyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	caPubPath := filepath.Join(sshdDir, "ca.pub")
	if err := os.WriteFile(caPubPath, ssh.MarshalAuthorizedKey(caSigner.PublicKey()), 0o644); err != nil {
		t.Fatal(err)
	}
	port := freeTCPPort(t)
	cfgPath := filepath.Join(sshdDir, "sshd_config")
	pidPath := filepath.Join(sshdDir, "sshd.pid")
	cfg := fmt.Sprintf(`Port %d
ListenAddress 127.0.0.1
HostKey %s
PidFile %s
AuthorizedKeysFile none
TrustedUserCAKeys %s
PasswordAuthentication no
KbdInteractiveAuthentication no
PubkeyAuthentication yes
UsePAM no
StrictModes no
AllowAgentForwarding no
AllowTcpForwarding no
PermitTTY no
LogLevel VERBOSE
`, port, hostKeyPath, pidPath, caPubPath)
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	var sshdLog syncBuffer
	sshdCmd := exec.Command(sshdPath, "-D", "-e", "-f", cfgPath)
	sshdCmd.Stdout = &sshdLog
	sshdCmd.Stderr = &sshdLog
	if err := sshdCmd.Start(); err != nil {
		t.Fatalf("start sshd: %v", err)
	}
	t.Cleanup(func() {
		if sshdCmd.Process != nil {
			_ = sshdCmd.Process.Kill()
		}
		_ = sshdCmd.Wait()
	})

	listenBanner := "Server listening on 127.0.0.1 port " + strconv.Itoa(port)
	for deadline := time.Now().Add(5 * time.Second); ; {
		if strings.Contains(sshdLog.String(), listenBanner) {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("sshd did not listen on 127.0.0.1:%d\nsshd log:\n%s", port, sshdLog.String())
		}
		time.Sleep(25 * time.Millisecond)
	}

	secretsDir := t.TempDir()
	secretPayload, err := json.Marshal(map[string]string{
		"private_key": string(userKeyPEM),
		"certificate": string(certBytes),
	})
	if err != nil {
		t.Fatal(err)
	}
	scopeDir := filepath.Join(secretsDir, "org-a", commandcenter.DefaultWorkspace)
	if err := os.MkdirAll(scopeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scopeDir, "ssh-cert-1.json"), secretPayload, 0o600); err != nil {
		t.Fatal(err)
	}
	resolver, err := commandcenter.NewDirectorySecretResolver(secretsDir)
	if err != nil {
		t.Fatal(err)
	}
	s, operator, mock := openTestStore(t, resolver)

	remoteDir := t.TempDir()
	remoteProg := filepath.Join(remoteDir, "ssh-helper")
	buildStaticLinuxBinary(t, remoteProg, `package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "echo":
		if len(os.Args) < 3 {
			os.Exit(2)
		}
		fmt.Printf("SSH_CERT_OK:%s\n", os.Args[2])
	case "spawn-sleep":
		if len(os.Args) < 3 {
			os.Exit(2)
		}
		cmd := exec.Command(os.Args[0], "child-sleep")
		if err := cmd.Start(); err != nil {
			os.Exit(3)
		}
		tmp := os.Args[2] + ".tmp"
		_ = os.WriteFile(tmp, []byte(fmt.Sprintf("%d %d\n", os.Getpid(), cmd.Process.Pid)), 0o644)
		_ = os.Rename(tmp, os.Args[2])
		_ = cmd.Wait()
	case "child-sleep":
		time.Sleep(60 * time.Second)
	case "spawn-trap-term":
		if len(os.Args) < 3 {
			os.Exit(2)
		}
		signal.Ignore(syscall.SIGTERM)
		cmd := exec.Command(os.Args[0], "child-trap-term")
		if err := cmd.Start(); err != nil {
			os.Exit(3)
		}
		tmp := os.Args[2] + ".tmp"
		_ = os.WriteFile(tmp, []byte(fmt.Sprintf("%d %d\n", os.Getpid(), cmd.Process.Pid)), 0o644)
		_ = os.Rename(tmp, os.Args[2])
		_ = cmd.Wait()
	case "child-trap-term":
		signal.Ignore(syscall.SIGTERM)
		time.Sleep(60 * time.Second)
	default:
		os.Exit(2)
	}
}
`)

	ctx := context.Background()
	adp, err := s.RegisterAdapter(ctx, operator, "reg-ssh", commandcenter.DefaultWorkspace, commandcenter.NewAdapter{
		ID:            "ssh-cert-live",
		Kind:          commandcenter.AdapterSSH,
		Version:       "1.0.0",
		CredentialRef: "ssh-cert-1",
		Capabilities: commandcenter.AdapterCapabilities{
			FileSystem:     "workspace",
			Network:        true,
			MaxConcurrency: 2,
		},
		SSH: &commandcenter.SSHAdapterConfig{
			Host:          "127.0.0.1",
			Port:          port,
			User:          curUser.Username,
			HostKeySHA256: ssh.FingerprintSHA256(hostSigner.PublicKey()),
			RemoteDir:     remoteDir,
			Programs:      []string{remoteProg},
		},
	})
	if err != nil {
		t.Fatalf("RegisterAdapter(ssh): %v", err)
	}
	probed, err := s.CheckAdapterHealth(ctx, operator, "probe-ssh", commandcenter.DefaultWorkspace, adp.ID)
	if err != nil || probed.Health != commandcenter.HealthHealthy {
		t.Fatalf("CheckAdapterHealth(ssh) err=%v adapter=%+v\nsshd log:\n%s", err, probed, sshdLog.String())
	}

	echoTask := startTaskForTest(t, s, operator, mock, "ssh-echo")
	echoExec, err := s.Execute(ctx, mock, "exec-ssh-echo", "demo", echoTask.ID, commandcenter.ExecutionRequest{
		Version:        echoTask.Version,
		LeaseID:        echoTask.LeaseID,
		AdapterID:      adp.ID,
		Argv:           []string{remoteProg, "echo", "verified-over-sshd"},
		TimeoutSeconds: 20,
	})
	if err != nil || echoExec.State != commandcenter.ExecutionSucceeded {
		t.Fatalf("Execute(ssh echo) err=%v exec=%+v\nsshd log:\n%s", err, echoExec, sshdLog.String())
	}
	if !strings.Contains(echoExec.Output, "SSH_CERT_OK:verified-over-sshd") {
		t.Fatalf("unexpected ssh echo output: %s", echoExec.Output)
	}
	if strings.Contains(echoExec.Output, "ssh-ed25519-cert-v01@openssh.com") || strings.Contains(echoExec.Output, "BEGIN OPENSSH PRIVATE KEY") {
		t.Fatalf("SSH credential leaked into output: %s", echoExec.Output)
	}

	cancelTask := startTaskForTest(t, s, operator, mock, "ssh-cancel")
	marker := filepath.Join(remoteDir, "ssh-pids.txt")
	type execResult struct {
		ex  commandcenter.Execution
		err error
	}
	done := make(chan execResult, 1)
	go func() {
		ex, execErr := s.Execute(ctx, mock, "exec-ssh-cancel", "demo", cancelTask.ID, commandcenter.ExecutionRequest{
			Version:        cancelTask.Version,
			LeaseID:        cancelTask.LeaseID,
			AdapterID:      adp.ID,
			Argv:           []string{remoteProg, "spawn-sleep", marker},
			TimeoutSeconds: 30,
		})
		done <- execResult{ex: ex, err: execErr}
	}()

	running := waitForRunningExecution(t, s, operator, cancelTask.ID)
	var parentPID, childPID int
	for deadline := time.Now().Add(10 * time.Second); ; {
		raw, readErr := os.ReadFile(marker)
		if readErr == nil {
			fields := strings.Fields(string(raw))
			if len(fields) == 2 {
				parentPID, _ = strconv.Atoi(fields[0])
				childPID, _ = strconv.Atoi(fields[1])
				if parentPID > 0 && childPID > 0 {
					break
				}
			}
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("ssh helper never wrote PIDs to %s\nsshd log:\n%s", marker, sshdLog.String())
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Cleanup(func() {
		if childPID > 0 {
			_ = syscall.Kill(childPID, syscall.SIGKILL)
		}
		if parentPID > 0 {
			_ = syscall.Kill(parentPID, syscall.SIGKILL)
		}
	})

	if _, err := s.CancelExecution(ctx, operator, "cancel-ssh", "demo", cancelTask.ID, running.ID, commandcenter.CancelExecution{}); err != nil {
		t.Fatalf("CancelExecution(ssh): %v", err)
	}
	res := <-done
	if res.err != nil {
		t.Fatalf("Execute(ssh cancel) err=%v", res.err)
	}
	if res.ex.State != commandcenter.ExecutionCancelled || !res.ex.TerminationUnconfirmed {
		t.Fatalf("expected ssh cancelled with termination_unconfirmed=true, got %+v", res.ex)
	}

	for deadline := time.Now().Add(3 * time.Second); ; {
		killErr := syscall.Kill(childPID, 0)
		if errors.Is(killErr, syscall.ESRCH) {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("descendant PID %d survived SSH process-group cancellation (last kill(0)=%v)", childPID, killErr)
		}
		time.Sleep(25 * time.Millisecond)
	}

	if _, busyErr := s.Execute(ctx, mock, "exec-ssh-blocked", "demo", cancelTask.ID, commandcenter.ExecutionRequest{
		Version:        cancelTask.Version,
		LeaseID:        cancelTask.LeaseID,
		AdapterID:      adp.ID,
		Argv:           []string{remoteProg, "echo", "blocked"},
		TimeoutSeconds: 20,
	}); !errors.Is(busyErr, commandcenter.ErrBusy) {
		t.Fatalf("expected ErrBusy while SSH termination unconfirmed, got %v", busyErr)
	}
	execPidPath := filepath.Join(remoteDir, ".cc-exec-"+res.ex.ID+".pid")
	execNoncePath := filepath.Join(remoteDir, ".cc-exec-"+res.ex.ID+".nonce")
	if _, statErr := os.Stat(execPidPath); statErr != nil {
		t.Fatalf("expected pidfile %s to remain until SSH termination confirmation: %v", execPidPath, statErr)
	}
	confirmed, err := s.CancelExecution(ctx, operator, "confirm-ssh", "demo", cancelTask.ID, res.ex.ID, commandcenter.CancelExecution{})
	if err != nil {
		t.Fatalf("CancelExecution(confirm ssh): %v", err)
	}
	if confirmed.TerminationUnconfirmed {
		t.Fatalf("expected CancelExecution to confirm SSH process-group exit, got %+v", confirmed)
	}
	if _, statErr := os.Stat(execPidPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected pidfile %s to be removed after confirmation, stat err=%v", execPidPath, statErr)
	}
	if _, statErr := os.Stat(execNoncePath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected noncefile %s to be removed after confirmation, stat err=%v", execNoncePath, statErr)
	}
	afterConfirm, err := s.Execute(ctx, mock, "exec-ssh-after-confirm", "demo", cancelTask.ID, commandcenter.ExecutionRequest{
		Version:        cancelTask.Version,
		LeaseID:        cancelTask.LeaseID,
		AdapterID:      adp.ID,
		Argv:           []string{remoteProg, "echo", "after-confirm"},
		TimeoutSeconds: 20,
	})
	if err != nil || afterConfirm.State != commandcenter.ExecutionSucceeded || afterConfirm.TerminationUnconfirmed {
		t.Fatalf("expected execution after SSH confirmation to succeed, err=%v exec=%+v", err, afterConfirm)
	}

	// Verify SIGTERM-ignoring workloads survive initial CancelExecution (kept fenced)
	// and are terminated via SIGKILL escalation on follow-up CancelExecution.
	trapTask := startTaskForTest(t, s, operator, mock, "ssh-cancel-trap")
	trapMarker := filepath.Join(remoteDir, "ssh-trap-pids.txt")
	trapDone := make(chan execResult, 1)
	go func() {
		ex, execErr := s.Execute(ctx, mock, "exec-ssh-cancel-trap", "demo", trapTask.ID, commandcenter.ExecutionRequest{
			Version:        trapTask.Version,
			LeaseID:        trapTask.LeaseID,
			AdapterID:      adp.ID,
			Argv:           []string{remoteProg, "spawn-trap-term", trapMarker},
			TimeoutSeconds: 30,
		})
		trapDone <- execResult{ex: ex, err: execErr}
	}()

	trapRunning := waitForRunningExecution(t, s, operator, trapTask.ID)
	var trapParentPID, trapChildPID int
	for deadline := time.Now().Add(10 * time.Second); ; {
		raw, readErr := os.ReadFile(trapMarker)
		if readErr == nil {
			fields := strings.Fields(string(raw))
			if len(fields) == 2 {
				trapParentPID, _ = strconv.Atoi(fields[0])
				trapChildPID, _ = strconv.Atoi(fields[1])
				if trapParentPID > 0 && trapChildPID > 0 {
					break
				}
			}
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("ssh trap helper never wrote PIDs to %s\nsshd log:\n%s", trapMarker, sshdLog.String())
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Cleanup(func() {
		if trapChildPID > 0 {
			_ = syscall.Kill(trapChildPID, syscall.SIGKILL)
		}
		if trapParentPID > 0 {
			_ = syscall.Kill(trapParentPID, syscall.SIGKILL)
		}
	})

	if _, err := s.CancelExecution(ctx, operator, "cancel-ssh-trap", "demo", trapTask.ID, trapRunning.ID, commandcenter.CancelExecution{}); err != nil {
		t.Fatalf("CancelExecution(ssh-trap): %v", err)
	}
	trapRes := <-trapDone
	if trapRes.err != nil {
		t.Fatalf("Execute(ssh-trap cancel) err=%v", trapRes.err)
	}
	if trapRes.ex.State != commandcenter.ExecutionCancelled || !trapRes.ex.TerminationUnconfirmed {
		t.Fatalf("expected ssh-trap cancelled with termination_unconfirmed=true, got %+v", trapRes.ex)
	}
	if killErr := syscall.Kill(trapChildPID, 0); killErr != nil {
		t.Fatalf("expected SIGTERM-ignoring child PID %d to still be alive before SIGKILL confirmation, kill(0)=%v", trapChildPID, killErr)
	}
	if _, busyErr := s.Execute(ctx, mock, "exec-ssh-trap-blocked", "demo", trapTask.ID, commandcenter.ExecutionRequest{
		Version:        trapTask.Version,
		LeaseID:        trapTask.LeaseID,
		AdapterID:      adp.ID,
		Argv:           []string{remoteProg, "echo", "trap-blocked"},
		TimeoutSeconds: 20,
	}); !errors.Is(busyErr, commandcenter.ErrBusy) {
		t.Fatalf("expected ErrBusy while SIGTERM-ignoring SSH group alive, got %v", busyErr)
	}

	trapConfirmed, err := s.CancelExecution(ctx, operator, "confirm-ssh-trap", "demo", trapTask.ID, trapRes.ex.ID, commandcenter.CancelExecution{})
	if err != nil {
		t.Fatalf("CancelExecution(confirm ssh-trap): %v", err)
	}
	if trapConfirmed.TerminationUnconfirmed {
		t.Fatalf("expected SIGKILL confirmation to clear TerminationUnconfirmed, got %+v", trapConfirmed)
	}
	for _, pid := range []int{trapParentPID, trapChildPID} {
		for deadline := time.Now().Add(3 * time.Second); ; {
			killErr := syscall.Kill(pid, 0)
			if errors.Is(killErr, syscall.ESRCH) {
				break
			}
			if !time.Now().Before(deadline) {
				t.Fatalf("SIGTERM-ignoring PID %d survived SSH SIGKILL confirmation (last kill(0)=%v)", pid, killErr)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	trapPidPath := filepath.Join(remoteDir, ".cc-exec-"+trapRes.ex.ID+".pid")
	if _, statErr := os.Stat(trapPidPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected pidfile %s removed after SIGKILL confirmation, stat err=%v", trapPidPath, statErr)
	}
	trapAfterConfirm, err := s.Execute(ctx, mock, "exec-ssh-trap-after-confirm", "demo", trapTask.ID, commandcenter.ExecutionRequest{
		Version:        trapTask.Version,
		LeaseID:        trapTask.LeaseID,
		AdapterID:      adp.ID,
		Argv:           []string{remoteProg, "echo", "after-trap-confirm"},
		TimeoutSeconds: 20,
	})
	if err != nil || trapAfterConfirm.State != commandcenter.ExecutionSucceeded || trapAfterConfirm.TerminationUnconfirmed {
		t.Fatalf("expected execution after SIGKILL confirmation to succeed, err=%v exec=%+v", err, trapAfterConfirm)
	}
}

func TestRealLinuxOSUserIsolationAndCancellation(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("real IsolationOSUser UID/GID drop test requires euid 0 (CAP_SETUID)")
	}

	root, err := os.MkdirTemp("", "cc-osuser-ws-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(root, "work")
	if err := os.MkdirAll(workDir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(workDir, 0o777); err != nil {
		t.Fatal(err)
	}

	secretDir, err := os.MkdirTemp("", "cc-osuser-rootonly-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(secretDir) })
	if err := os.Chmod(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "root-only.txt")
	if err := os.WriteFile(secretFile, []byte("top-secret-root-file"), 0o600); err != nil {
		t.Fatal(err)
	}

	prog := filepath.Join(root, "osuser-helper")
	buildStaticLinuxBinary(t, prog, `package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "probe":
		if len(os.Args) < 3 {
			os.Exit(2)
		}
		groups, _ := os.Getgroups()
		tmpErr := os.WriteFile(filepath.Join(os.Getenv("TMPDIR"), "ok.txt"), []byte("ok"), 0o600)
		cacheErr := os.WriteFile(filepath.Join(os.Getenv("HOME"), ".cache", "ok.txt"), []byte("ok"), 0o600)
		_, readErr := os.ReadFile(os.Args[2])
		fmt.Printf("UID=%d EUID=%d GID=%d EGID=%d\n", os.Getuid(), os.Geteuid(), os.Getgid(), os.Getegid())
		fmt.Printf("GROUPS=%d\n", len(groups))
		fmt.Printf("TMPDIR_WRITABLE=%v\n", tmpErr == nil)
		fmt.Printf("HOME_CACHE_WRITABLE=%v\n", cacheErr == nil)
		fmt.Printf("ROOT_FILE_DENIED=%v\n", errors.Is(readErr, os.ErrPermission))
		fmt.Printf("LEAK=%s\n", os.Getenv("HOST_SECRET_SHOULD_NOT_LEAK"))
	case "spawn-sleep":
		if len(os.Args) < 3 {
			os.Exit(2)
		}
		cmd := exec.Command(os.Args[0], "child-sleep")
		if err := cmd.Start(); err != nil {
			os.Exit(3)
		}
		tmp := os.Args[2] + ".tmp"
		_ = os.WriteFile(tmp, []byte(fmt.Sprintf("%d %d\n", os.Getpid(), cmd.Process.Pid)), 0o644)
		_ = os.Rename(tmp, os.Args[2])
		_ = cmd.Wait()
	case "child-sleep":
		time.Sleep(60 * time.Second)
	default:
		os.Exit(2)
	}
}
`)

	s, operator, mock := openTestStore(t, nil)
	ctx := context.Background()
	adp, err := s.RegisterAdapter(ctx, operator, "reg-osuser", commandcenter.DefaultWorkspace, commandcenter.NewAdapter{
		ID:      "local-osuser",
		Kind:    commandcenter.AdapterLocal,
		Version: "1.0.0",
		Capabilities: commandcenter.AdapterCapabilities{
			FileSystem:     "workspace",
			Network:        false,
			MaxConcurrency: 2,
		},
		Local: &commandcenter.LocalAdapterConfig{
			Root:     root,
			Programs: []string{prog},
			Isolation: &commandcenter.OSIsolationConfig{
				Mode:     commandcenter.IsolationOSUser,
				RunAsUID: 65534,
				RunAsGID: 65534,
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterAdapter(os_user): %v", err)
	}
	probed, err := s.CheckAdapterHealth(ctx, operator, "probe-osuser", commandcenter.DefaultWorkspace, adp.ID)
	if err != nil || probed.Health != commandcenter.HealthHealthy {
		t.Fatalf("CheckAdapterHealth(os_user) err=%v adapter=%+v", err, probed)
	}

	t.Setenv("HOST_SECRET_SHOULD_NOT_LEAK", "top-secret-host-token")
	probeTask := startTaskForTest(t, s, operator, mock, "osuser-probe")
	probeExec, err := s.Execute(ctx, mock, "exec-osuser-probe", "demo", probeTask.ID, commandcenter.ExecutionRequest{
		Version:        probeTask.Version,
		LeaseID:        probeTask.LeaseID,
		AdapterID:      adp.ID,
		Argv:           []string{prog, "probe", secretFile},
		TimeoutSeconds: 20,
	})
	if err != nil || probeExec.State != commandcenter.ExecutionSucceeded {
		t.Fatalf("Execute(os_user probe) err=%v exec=%+v", err, probeExec)
	}
	for _, want := range []string{
		"UID=65534 EUID=65534 GID=65534 EGID=65534",
		"GROUPS=0",
		"TMPDIR_WRITABLE=true",
		"HOME_CACHE_WRITABLE=true",
		"ROOT_FILE_DENIED=true",
		"LEAK=\n",
	} {
		if !strings.Contains(probeExec.Output, want) {
			t.Fatalf("os_user probe output missing %q:\n%s", want, probeExec.Output)
		}
	}
	if strings.Contains(probeExec.Output, "top-secret-host-token") || strings.Contains(probeExec.Output, "top-secret-root-file") {
		t.Fatalf("secret leaked into os_user output: %s", probeExec.Output)
	}

	cancelTask := startTaskForTest(t, s, operator, mock, "osuser-cancel")
	marker := filepath.Join(workDir, "pids.txt")
	type execResult struct {
		ex  commandcenter.Execution
		err error
	}
	done := make(chan execResult, 1)
	go func() {
		ex, execErr := s.Execute(ctx, mock, "exec-osuser-cancel", "demo", cancelTask.ID, commandcenter.ExecutionRequest{
			Version:        cancelTask.Version,
			LeaseID:        cancelTask.LeaseID,
			AdapterID:      adp.ID,
			Argv:           []string{prog, "spawn-sleep", marker},
			TimeoutSeconds: 30,
		})
		done <- execResult{ex: ex, err: execErr}
	}()

	running := waitForRunningExecution(t, s, operator, cancelTask.ID)
	var parentPID, childPID int
	for deadline := time.Now().Add(10 * time.Second); ; {
		raw, readErr := os.ReadFile(marker)
		if readErr == nil {
			fields := strings.Fields(string(raw))
			if len(fields) == 2 {
				parentPID, _ = strconv.Atoi(fields[0])
				childPID, _ = strconv.Atoi(fields[1])
				if parentPID > 0 && childPID > 0 {
					break
				}
			}
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("os_user helper never wrote PIDs to %s", marker)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Cleanup(func() {
		if childPID > 0 {
			_ = syscall.Kill(childPID, syscall.SIGKILL)
		}
		if parentPID > 0 {
			_ = syscall.Kill(parentPID, syscall.SIGKILL)
		}
	})

	if _, err := s.CancelExecution(ctx, operator, "cancel-osuser", "demo", cancelTask.ID, running.ID, commandcenter.CancelExecution{}); err != nil {
		t.Fatalf("CancelExecution(os_user): %v", err)
	}
	res := <-done
	if res.err != nil {
		t.Fatalf("Execute(os_user cancel) err=%v", res.err)
	}
	if res.ex.State != commandcenter.ExecutionCancelled {
		t.Fatalf("expected os_user cancelled, got %+v", res.ex)
	}

	for deadline := time.Now().Add(3 * time.Second); ; {
		killErr := syscall.Kill(childPID, 0)
		if errors.Is(killErr, syscall.ESRCH) {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("descendant PID %d survived os_user process-group cancellation (last kill(0)=%v)", childPID, killErr)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
