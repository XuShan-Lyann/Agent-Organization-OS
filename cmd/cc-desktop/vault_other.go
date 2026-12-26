//go:build !windows

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	posixVaultFile = "vault.gcm.json"
	posixKeyFile   = "vault.key"
)

type posixVault struct {
	mu        sync.Mutex
	vaultPath string
	keyPath   string
}

func NewSecretVault(configDir string) (SecretVault, error) {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return nil, err
	}
	return &posixVault{
		vaultPath: filepath.Join(configDir, posixVaultFile),
		keyPath:   filepath.Join(configDir, posixKeyFile),
	}, nil
}

func (v *posixVault) Backend() string { return "posix-aes256gcm-0600" }

func (v *posixVault) loadOrCreateKey() ([]byte, error) {
	info, err := os.Stat(v.keyPath)
	if err == nil {
		if info.Mode().Perm()&0o077 != 0 {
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

func (v *posixVault) loadMap() (map[string]string, error) {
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

func (v *posixVault) Set(ref, secret string) error {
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

func (v *posixVault) Get(ref string) (string, error) {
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

func (v *posixVault) Delete(ref string) error {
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
