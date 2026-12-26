// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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
