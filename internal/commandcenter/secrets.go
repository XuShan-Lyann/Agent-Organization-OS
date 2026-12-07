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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const maxSecretFileBytes = 64 << 10

var secretReferencePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// DirectorySecretResolver is a host-supplied local secret store. Credential
// material lives outside the Command Center database in one JSON document per
// opaque reference. Resolve re-reads the file on every call, so rotating or
// revoking a credential takes effect on the next dial without a restart.
//
// It is deliberately conservative: references cannot contain path separators
// or "..", only regular files are read, size is bounded, and unknown document
// fields are rejected. A nil resolver keeps SSH fail-closed behavior.
type DirectorySecretResolver struct {
	Dir string
}

func NewDirectorySecretResolver(dir string) (*DirectorySecretResolver, error) {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return nil, errors.New("secret store directory is required")
	}
	info, err := os.Stat(clean)
	if err != nil {
		return nil, fmt.Errorf("secret store directory: %w", err)
	}
	if !info.IsDir() {
		return nil, errors.New("secret store path is not a directory")
	}
	absolute, err := filepath.Abs(clean)
	if err != nil {
		return nil, err
	}
	return &DirectorySecretResolver{Dir: absolute}, nil
}

func (r *DirectorySecretResolver) Resolve(ctx context.Context, scope SecretScope, reference string) (Secret, error) {
	if r == nil || r.Dir == "" {
		return Secret{}, errors.New("secret store is not configured")
	}
	if err := ctx.Err(); err != nil {
		return Secret{}, err
	}
	if !validID(scope.TenantID) || !validID(scope.WorkspaceID) || !validID(scope.ActorID) {
		return Secret{}, errors.New("invalid secret scope")
	}
	if !secretReferencePattern.MatchString(reference) || strings.Contains(reference, "..") {
		return Secret{}, errors.New("invalid credential reference")
	}
	root, err := filepath.Abs(r.Dir)
	if err != nil {
		return Secret{}, err
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Secret{}, fmt.Errorf("secret store directory: %w", err)
	}
	scopeDir := filepath.Join(resolvedRoot, scope.TenantID, scope.WorkspaceID)
	resolvedScope, err := filepath.EvalSymlinks(scopeDir)
	if err != nil {
		return Secret{}, fmt.Errorf("credential scope unavailable: %w", err)
	}
	rel, err := filepath.Rel(resolvedRoot, resolvedScope)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return Secret{}, errors.New("credential scope escapes the secret store")
	}
	target := filepath.Join(resolvedScope, reference+".json")
	if filepath.Dir(target) != resolvedScope {
		return Secret{}, errors.New("credential reference escapes the secret store")
	}
	info, err := os.Lstat(target)
	if err != nil {
		return Secret{}, fmt.Errorf("credential reference unavailable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Secret{}, errors.New("credential reference is not a regular file")
	}
	if info.Size() > maxSecretFileBytes {
		return Secret{}, errors.New("credential reference exceeds the size bound")
	}
	file, err := os.Open(target)
	if err != nil {
		return Secret{}, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return Secret{}, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return Secret{}, errors.New("credential reference changed while opening")
	}
	if opened.Size() > maxSecretFileBytes {
		return Secret{}, errors.New("credential reference exceeds the size bound")
	}
	var document struct {
		Password      string `json:"password"`
		PrivateKey    string `json:"private_key"`
		Passphrase    string `json:"passphrase"`
		Certificate   string `json:"certificate"`
		WebhookSecret string `json:"webhook_secret"`
		RemoteToken   string `json:"remote_token"`
	}
	decoder := json.NewDecoder(io.LimitReader(file, maxSecretFileBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil {
		return Secret{}, fmt.Errorf("credential document: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Secret{}, errors.New("credential document has trailing content")
	}
	secret := Secret{
		Password:      []byte(document.Password),
		PrivateKey:    []byte(document.PrivateKey),
		Passphrase:    []byte(document.Passphrase),
		Certificate:   []byte(document.Certificate),
		WebhookSecret: []byte(document.WebhookSecret),
		RemoteToken:   []byte(document.RemoteToken),
	}
	if len(secret.Certificate) > 0 && len(secret.PrivateKey) == 0 {
		return Secret{}, errors.New("certificate requires private_key")
	}
	if len(secret.Password) == 0 && len(secret.PrivateKey) == 0 && len(secret.WebhookSecret) == 0 && len(secret.RemoteToken) == 0 {
		return Secret{}, errors.New("credential reference has no usable secret")
	}
	return secret, nil
}
