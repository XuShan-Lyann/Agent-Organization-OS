//go:build windows

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const dpapiVaultFile = "vault.dpapi.json"

type dpapiVault struct {
	mu        sync.Mutex
	vaultPath string
}

func NewSecretVault(configDir string) (SecretVault, error) {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return nil, err
	}
	return &dpapiVault{
		vaultPath: filepath.Join(configDir, dpapiVaultFile),
	}, nil
}

func (v *dpapiVault) Backend() string { return "windows-dpapi" }

func bytesToDataBlob(data []byte) *windows.DataBlob {
	if len(data) == 0 {
		return &windows.DataBlob{}
	}
	return &windows.DataBlob{
		Size: uint32(len(data)),
		Data: &data[0],
	}
}

func dataBlobToBytesAndFree(blob *windows.DataBlob) []byte {
	if blob == nil || blob.Data == nil {
		return nil
	}
	defer func() {
		_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(blob.Data)))
	}()
	if blob.Size == 0 {
		return nil
	}
	src := unsafe.Slice(blob.Data, int(blob.Size))
	out := make([]byte, len(src))
	copy(out, src)
	return out
}

func (v *dpapiVault) loadMap() (map[string]string, error) {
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

func (v *dpapiVault) Set(ref, secret string) error {
	cleanRef, err := validateVaultRef(ref)
	if err != nil {
		return err
	}
	if strings.TrimSpace(secret) == "" {
		return errors.New("secret must not be empty")
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	plain := []byte(secret)
	entropy := []byte("openagent-desktop/v1:" + cleanRef)
	var out windows.DataBlob
	if err := windows.CryptProtectData(
		bytesToDataBlob(plain),
		nil,
		bytesToDataBlob(entropy),
		0,
		nil,
		windows.CRYPTPROTECT_UI_FORBIDDEN,
		&out,
	); err != nil {
		return err
	}
	sealed := dataBlobToBytesAndFree(&out)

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

func (v *dpapiVault) Get(ref string) (string, error) {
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
	entropy := []byte("openagent-desktop/v1:" + cleanRef)
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(
		bytesToDataBlob(sealed),
		nil,
		bytesToDataBlob(entropy),
		0,
		nil,
		windows.CRYPTPROTECT_UI_FORBIDDEN,
		&out,
	); err != nil {
		return "", err
	}
	plain := dataBlobToBytesAndFree(&out)
	return string(plain), nil
}

func (v *dpapiVault) Delete(ref string) error {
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
