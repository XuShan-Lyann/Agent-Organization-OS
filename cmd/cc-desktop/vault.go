// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	posixVaultFile     = "vault.gcm.json"
	posixKeyFile       = "vault.key"
	keyringServiceName = "openagent-desktop"
	keyringTimeout     = 5 * time.Second
	keyringProbeTime   = 1500 * time.Millisecond
	maxKeyringOutput   = 64 << 10
)

var (
	redactedPEMBlockRE  = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	redactedCCPATRE     = regexp.MustCompile(`ccpat_[A-Za-z0-9_-]+`)
	redactedGitHubRE    = regexp.MustCompile(`gh[pousr]_[A-Za-z0-9_]{16,}`)
	redactedOpenAIKeyRE = regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`)
	redactedAWSKeyRE    = regexp.MustCompile(`AKIA[0-9A-Z]{16}`)
)

// SecretVault stores desktop bearer tokens or session cookies encrypted at rest.
type SecretVault interface {
	Set(ref, secret string) error
	Get(ref string) (string, error)
	Delete(ref string) error
	Backend() string
}

// ErrSecretNotFound is returned when a credential reference is absent from SecretVault.
var ErrSecretNotFound = errors.New("secret reference not found")

func validateVaultRef(ref string) (string, error) {
	trimmed := strings.TrimSpace(ref)
	if !validRefPattern.MatchString(trimmed) {
		return "", fmt.Errorf("invalid credentialRef: %q", ref)
	}
	return trimmed, nil
}

func writeFileAtomic0600(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// RedactSecrets replaces every occurrence of any non-empty secret in text.
func RedactSecrets(text string, secrets ...string) string {
	out := text
	for _, secret := range secrets {
		if secret != "" {
			out = strings.ReplaceAll(out, secret, "[REDACTED]")
		}
	}
	return out
}

// RedactSensitivePatterns scrubs known token/key formats plus explicit vault secrets.
func RedactSensitivePatterns(text string, extraSecrets ...string) string {
	out := RedactSecrets(text, extraSecrets...)
	out = redactedPEMBlockRE.ReplaceAllString(out, "[REDACTED:private_key]")
	out = redactedCCPATRE.ReplaceAllString(out, "[REDACTED]")
	out = redactedGitHubRE.ReplaceAllString(out, "[REDACTED]")
	out = redactedOpenAIKeyRE.ReplaceAllString(out, "[REDACTED]")
	out = redactedAWSKeyRE.ReplaceAllString(out, "[REDACTED]")
	return out
}

// fileGCMVault stores credentials sealed with AES-256-GCM using a 0600 local key file.
// It lives in the platform-neutral file so Windows and Linux tests both exercise it.
type fileGCMVault struct {
	mu        sync.Mutex
	vaultPath string
	keyPath   string
}

func newFileGCMVault(configDir string) (*fileGCMVault, error) {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return nil, err
	}
	return &fileGCMVault{
		vaultPath: filepath.Join(configDir, posixVaultFile),
		keyPath:   filepath.Join(configDir, posixKeyFile),
	}, nil
}

func (v *fileGCMVault) Backend() string { return "posix-aes256gcm-0600" }

func (v *fileGCMVault) loadOrCreateKey() ([]byte, error) {
	info, err := os.Stat(v.keyPath)
	if err == nil {
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("vault key file %s has unsafe permissions %o", v.keyPath, info.Mode().Perm())
		}
		key, readErr := os.ReadFile(v.keyPath)
		if readErr != nil {
			return nil, readErr
		}
		if len(key) != 32 {
			return nil, errors.New("vault key file has invalid length")
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := writeFileAtomic0600(v.keyPath, key); err != nil {
		return nil, err
	}
	return key, nil
}

func (v *fileGCMVault) loadMap() (map[string]string, error) {
	data, err := os.ReadFile(v.vaultPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	var m map[string]string
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]string{}
	}
	return m, nil
}

func (v *fileGCMVault) Set(ref, secret string) error {
	cleanRef, err := validateVaultRef(ref)
	if err != nil {
		return err
	}
	if strings.TrimSpace(secret) == "" {
		return errors.New("secret must not be empty")
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	key, err := v.loadOrCreateKey()
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	aad := []byte("openagent-desktop/v1:" + cleanRef)
	sealed := aead.Seal(nonce, nonce, []byte(secret), aad)

	m, err := v.loadMap()
	if err != nil {
		return err
	}
	m[cleanRef] = base64.StdEncoding.EncodeToString(sealed)
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic0600(v.vaultPath, append(raw, '\n'))
}

func (v *fileGCMVault) Get(ref string) (string, error) {
	cleanRef, err := validateVaultRef(ref)
	if err != nil {
		return "", err
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	m, err := v.loadMap()
	if err != nil {
		return "", err
	}
	encoded, ok := m[cleanRef]
	if !ok {
		return "", ErrSecretNotFound
	}
	sealed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	key, err := v.loadOrCreateKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(sealed) < aead.NonceSize() {
		return "", errors.New("corrupt vault ciphertext")
	}
	nonce, ciphertext := sealed[:aead.NonceSize()], sealed[aead.NonceSize():]
	aad := []byte("openagent-desktop/v1:" + cleanRef)
	plain, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (v *fileGCMVault) Delete(ref string) error {
	cleanRef, err := validateVaultRef(ref)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	m, err := v.loadMap()
	if err != nil {
		return err
	}
	if _, ok := m[cleanRef]; !ok {
		return nil
	}
	delete(m, cleanRef)
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic0600(v.vaultPath, append(raw, '\n'))
}

type keyringExecFunc func(ctx context.Context, name string, args []string, stdin string, env []string) (stdout, stderr string, err error)

func encodeVaultEnvelope(secret string) string {
	return "oa1_" + base64.RawURLEncoding.EncodeToString([]byte(secret))
}

func decodeVaultEnvelope(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrSecretNotFound
	}
	if b64, ok := strings.CutPrefix(trimmed, "oa1_"); ok {
		decoded, err := base64.RawURLEncoding.DecodeString(b64)
		if err != nil {
			return "", errors.New("corrupt keyring secret envelope")
		}
		return string(decoded), nil
	}
	return trimmed, nil
}

func keyringAccount(cleanRef string) string {
	return "ref:" + cleanRef
}

func allowedKeyringEnv(getenv func(string) string) []string {
	keys := []string{
		"PATH", "HOME", "USER", "LOGNAME", "TMPDIR",
		"DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR",
		"DISPLAY", "WAYLAND_DISPLAY", "SECURITYSESSIONID",
	}
	out := make([]string, 0, len(keys)+1)
	for _, k := range keys {
		if v := getenv(k); v != "" {
			out = append(out, k+"="+v)
		}
	}
	out = append(out, "LC_ALL=C")
	return out
}

func runKeyringCommand(ctx context.Context, name string, args []string, stdin string, env []string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	outBuf := &limitedBuffer{limit: maxKeyringOutput}
	errBuf := &limitedBuffer{limit: maxKeyringOutput}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf
	err := cmd.Run()
	return outBuf.buf.String(), errBuf.buf.String(), err
}

func isKeyringNotFound(err error, stderr string) bool {
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, "could not be found") ||
		strings.Contains(lower, "not found") ||
		strings.Contains(lower, "no matching")
}

type cliKeyringVault struct {
	backend string
	bin     string
	mode    string // "macos" or "linux"
	legacy  SecretVault
	getenv  func(string) string
	runner  keyringExecFunc
	mu      sync.Mutex
}

func newMacOSKeychainVault(bin string, legacy SecretVault, runner keyringExecFunc) SecretVault {
	return &cliKeyringVault{
		backend: "macos-keychain",
		bin:     bin,
		mode:    "macos",
		legacy:  legacy,
		getenv:  os.Getenv,
		runner:  runner,
	}
}

func newLinuxSecretServiceVault(bin string, legacy SecretVault, runner keyringExecFunc) SecretVault {
	return &cliKeyringVault{
		backend: "linux-secret-service",
		bin:     bin,
		mode:    "linux",
		legacy:  legacy,
		getenv:  os.Getenv,
		runner:  runner,
	}
}

func (v *cliKeyringVault) Backend() string { return v.backend }

func (v *cliKeyringVault) exec(args []string, stdin string, timeout time.Duration) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	envFn := v.getenv
	if envFn == nil {
		envFn = os.Getenv
	}
	return v.runner(ctx, v.bin, args, stdin, allowedKeyringEnv(envFn))
}

func (v *cliKeyringVault) Set(ref, secret string) error {
	cleanRef, err := validateVaultRef(ref)
	if err != nil {
		return err
	}
	if strings.TrimSpace(secret) == "" {
		return errors.New("secret must not be empty")
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	acct := keyringAccount(cleanRef)
	encoded := encodeVaultEnvelope(secret)
	var stderr string
	if v.mode == "macos" {
		line := fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n", keyringServiceName, acct, encoded)
		_, stderr, err = v.exec([]string{"-i"}, line, keyringTimeout)
	} else {
		args := []string{"store", "--label=OpenAgent Desktop (" + cleanRef + ")", "service", keyringServiceName, "account", acct}
		_, stderr, err = v.exec(args, encoded, keyringTimeout)
	}
	if err != nil || strings.TrimSpace(stderr) != "" {
		detail := strings.TrimSpace(stderr)
		if detail == "" && err != nil {
			detail = err.Error()
		}
		return fmt.Errorf("%s set failed: %s", v.backend, RedactSecrets(detail, secret, encoded))
	}
	if v.legacy != nil {
		_ = v.legacy.Delete(cleanRef)
	}
	return nil
}

func (v *cliKeyringVault) Get(ref string) (string, error) {
	cleanRef, err := validateVaultRef(ref)
	if err != nil {
		return "", err
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	acct := keyringAccount(cleanRef)
	var stdout, stderr string
	if v.mode == "macos" {
		line := fmt.Sprintf("find-generic-password -s %s -a %s -w\n", keyringServiceName, acct)
		stdout, stderr, err = v.exec([]string{"-i"}, line, keyringTimeout)
	} else {
		args := []string{"lookup", "service", keyringServiceName, "account", acct}
		stdout, stderr, err = v.exec(args, "", keyringTimeout)
	}
	if err == nil && strings.TrimSpace(stderr) == "" && strings.TrimSpace(stdout) != "" {
		return decodeVaultEnvelope(stdout)
	}
	if (err == nil && strings.TrimSpace(stderr) == "" && strings.TrimSpace(stdout) == "") || isKeyringNotFound(err, stderr) {
		if v.legacy != nil {
			if legacyVal, lErr := v.legacy.Get(cleanRef); lErr == nil {
				return legacyVal, nil
			}
		}
		return "", ErrSecretNotFound
	}
	detail := strings.TrimSpace(stderr)
	if detail == "" && err != nil {
		detail = err.Error()
	}
	return "", fmt.Errorf("%s get failed: %s", v.backend, detail)
}

func (v *cliKeyringVault) Delete(ref string) error {
	cleanRef, err := validateVaultRef(ref)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	acct := keyringAccount(cleanRef)
	var stderr string
	if v.mode == "macos" {
		line := fmt.Sprintf("delete-generic-password -s %s -a %s\n", keyringServiceName, acct)
		_, stderr, err = v.exec([]string{"-i"}, line, keyringTimeout)
	} else {
		args := []string{"clear", "service", keyringServiceName, "account", acct}
		_, stderr, err = v.exec(args, "", keyringTimeout)
	}
	if err != nil || strings.TrimSpace(stderr) != "" {
		if !isKeyringNotFound(err, stderr) {
			detail := strings.TrimSpace(stderr)
			if detail == "" && err != nil {
				detail = err.Error()
			}
			return fmt.Errorf("%s delete failed: %s", v.backend, detail)
		}
	}
	if v.legacy != nil {
		_ = v.legacy.Delete(cleanRef)
	}
	return nil
}

func selectPosixSecretVault(goos, configDir string, getenv func(string) string, lookPath func(string) (string, error), runner keyringExecFunc) (SecretVault, error) {
	legacy, err := newFileGCMVault(configDir)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(getenv("OPENAGENT_DESKTOP_VAULT")), "file") {
		return legacy, nil
	}
	env := allowedKeyringEnv(getenv)
	switch goos {
	case "darwin":
		bin := "/usr/bin/security"
		if info, statErr := os.Stat(bin); statErr != nil || info.IsDir() {
			resolved, lpErr := lookPath("security")
			if lpErr != nil {
				return legacy, nil
			}
			bin = resolved
		}
		ctx, cancel := context.WithTimeout(context.Background(), keyringProbeTime)
		_, stderr, runErr := runner(ctx, bin, []string{"-i"}, "list-keychains\n", env)
		cancel()
		if runErr == nil && strings.TrimSpace(stderr) == "" {
			v := newMacOSKeychainVault(bin, legacy, runner).(*cliKeyringVault)
			v.getenv = getenv
			return v, nil
		}
	case "linux":
		if strings.TrimSpace(getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
			return legacy, nil
		}
		bin, lpErr := lookPath("secret-tool")
		if lpErr != nil {
			return legacy, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), keyringProbeTime)
		_, stderr, runErr := runner(ctx, bin, []string{"search", "service", keyringServiceName}, "", env)
		cancel()
		if runErr == nil && strings.TrimSpace(stderr) == "" {
			v := newLinuxSecretServiceVault(bin, legacy, runner).(*cliKeyringVault)
			v.getenv = getenv
			return v, nil
		}
	}
	return legacy, nil
}
