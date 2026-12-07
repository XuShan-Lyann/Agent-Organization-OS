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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The directory store is layered by tenant and workspace: a credential
// document for one scope is never visible to another scope, even when the
// reference string is identical.
func writeSecretDocument(t *testing.T, dir, reference, body string) string {
	t.Helper()
	scopeDir := filepath.Join(dir, "org-a", "workspace")
	if err := os.MkdirAll(scopeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(scopeDir, reference+".json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func testSecretScope() SecretScope {
	return SecretScope{TenantID: "org-a", WorkspaceID: "workspace", ActorID: "operator"}
}

func TestDirectorySecretResolverReadsAndRotates(t *testing.T) {
	dir := t.TempDir()
	resolver, err := NewDirectorySecretResolver(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeSecretDocument(t, dir, "ssh-main", `{"password":"first","private_key":"key-material","passphrase":"p"}`)
	secret, err := resolver.Resolve(ctx, testSecretScope(), "ssh-main")
	if err != nil {
		t.Fatal(err)
	}
	if string(secret.Password) != "first" || string(secret.PrivateKey) != "key-material" || string(secret.Passphrase) != "p" {
		t.Fatalf("secret=%+v", secret)
	}
	// Rotation takes effect on the very next dial without a restart.
	writeSecretDocument(t, dir, "ssh-main", `{"password":"rotated"}`)
	rotated, err := resolver.Resolve(ctx, testSecretScope(), "ssh-main")
	if err != nil || string(rotated.Password) != "rotated" || len(rotated.PrivateKey) != 0 {
		t.Fatalf("rotated=%+v err=%v", rotated, err)
	}
	// Revocation by deletion fails closed.
	if err := os.Remove(filepath.Join(dir, "org-a", "workspace", "ssh-main.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.Resolve(ctx, testSecretScope(), "ssh-main"); err == nil {
		t.Fatal("deleted credential resolved")
	}
}

func TestDirectorySecretResolverIsolatesScopesAndRejectsUnsafeReferences(t *testing.T) {
	dir := t.TempDir()
	resolver, err := NewDirectorySecretResolver(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeSecretDocument(t, dir, "safe", `{"password":"ok"}`)
	// A different workspace sharing the same reference must not read the
	// first scope's material, whether its scope directory exists or not.
	other := SecretScope{TenantID: "org-a", WorkspaceID: "other-workspace", ActorID: "operator"}
	if _, err := resolver.Resolve(ctx, other, "safe"); err == nil {
		t.Fatal("cross-scope reference resolved")
	}
	for _, reference := range []string{"../safe", "sub/safe", `..\safe`, "", "a b", strings.Repeat("x", 101), "safe.json", ".."} {
		if _, err := resolver.Resolve(ctx, testSecretScope(), reference); err == nil {
			t.Fatalf("reference %q was accepted", reference)
		}
	}
	if _, err := resolver.Resolve(ctx, testSecretScope(), "safe"); err != nil {
		t.Fatalf("safe reference rejected: %v", err)
	}
	for _, brokenScope := range []SecretScope{
		{},
		{TenantID: "org-a"},
		{TenantID: "org-a", WorkspaceID: "workspace"},
		{TenantID: "", WorkspaceID: "workspace", ActorID: "operator"},
		{TenantID: "org-a", WorkspaceID: "", ActorID: "operator"},
		{TenantID: "org-a", WorkspaceID: "workspace", ActorID: ""},
		{TenantID: "bad id", WorkspaceID: "workspace", ActorID: "operator"},
	} {
		if _, err := resolver.Resolve(ctx, brokenScope, "safe"); err == nil {
			t.Fatalf("scope %+v was accepted", brokenScope)
		}
	}
	if _, err := NewDirectorySecretResolver(filepath.Join(dir, "safe.json")); err == nil {
		t.Fatal("file path accepted as secret store")
	}
	if _, err := NewDirectorySecretResolver(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing directory accepted")
	}
}

func TestDirectorySecretResolverRejectsMalformedDocuments(t *testing.T) {
	dir := t.TempDir()
	resolver, err := NewDirectorySecretResolver(dir)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		body string
	}{
		{"unknown field", `{"password":"x","token":"y"}`},
		{"trailing content", `{"password":"x"} {"password":"y"}`},
		{"not json", `not-json`},
		{"empty secret", `{}`},
		{"oversized", `{"password":"` + strings.Repeat("x", maxSecretFileBytes) + `"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeSecretDocument(t, dir, "case", tc.body)
			if _, err := resolver.Resolve(ctx, testSecretScope(), "case"); err == nil {
				t.Fatal("malformed document accepted")
			}
		})
	}
}

func TestDirectorySecretResolverLoadsSSHCertificateAndRejectsOrphanCert(t *testing.T) {
	dir := t.TempDir()
	resolver, err := NewDirectorySecretResolver(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeSecretDocument(t, dir, "ssh-cert", `{"private_key":"key-pem","certificate":"ssh-ed25519-cert-v01@openssh.com AAAAtestcert"}`)
	secret, err := resolver.Resolve(ctx, testSecretScope(), "ssh-cert")
	if err != nil {
		t.Fatalf("Resolve(ssh-cert) error = %v", err)
	}
	if string(secret.PrivateKey) != "key-pem" || string(secret.Certificate) != "ssh-ed25519-cert-v01@openssh.com AAAAtestcert" {
		t.Fatalf("unexpected secret=%+v", secret)
	}
	writeSecretDocument(t, dir, "orphan-cert", `{"certificate":"ssh-ed25519-cert-v01@openssh.com AAAAtestcert"}`)
	if _, err := resolver.Resolve(ctx, testSecretScope(), "orphan-cert"); err == nil {
		t.Fatal("orphan certificate without private_key was accepted")
	}
}
