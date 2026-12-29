// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"time"
)

const (
	InstallManifestSchema = "openagent.desktop-install/v1"
	PackageMetadataSchema = "openagent.desktop-package/v1"
	installManifestName   = "install-manifest.json"
	checksumsFileName     = "SHA256SUMS"
)

var (
	deterministicArchiveTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	validVersionPattern      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	validPlatformToken       = regexp.MustCompile(`^[a-z0-9]{2,16}$`)
	validSHA256HexPattern    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// InstallOptions controls user-scoped binary installation.
type InstallOptions struct {
	ConfigDir    string
	InstallDir   string
	BinDir       string
	SourceBinary string
	GOOS         string
	GOARCH       string
	Commit       string
	GoVersion    string
	StopRunning  bool
}

// InstallManifest records an installed local desktop binary without secrets.
type InstallManifest struct {
	SchemaVersion    string `json:"schema_version"`
	GOOS             string `json:"goos"`
	GOARCH           string `json:"goarch"`
	GoVersion        string `json:"go_version"`
	Commit           string `json:"commit,omitempty"`
	BinaryPath       string `json:"binary_path"`
	BinaryBytes      int64  `json:"binary_bytes"`
	BinarySHA256     string `json:"binary_sha256"`
	SecondaryBinPath string `json:"secondary_bin_path,omitempty"`
	InstalledAt      string `json:"installed_at"`
}

// UninstallReport summarizes what uninstall removed and preserved.
type UninstallReport struct {
	OK              bool     `json:"ok"`
	StoppedInstance bool     `json:"stopped_instance"`
	RemovedFiles    []string `json:"removed_files"`
	PurgedConfig    bool     `json:"purged_config"`
	InstallDir      string   `json:"install_dir"`
}

// PackageTarget describes a compiled binary to include in a release bundle.
type PackageTarget struct {
	GOOS       string
	GOARCH     string
	BinaryPath string
}

// PackageMetadata is written inside every unsigned desktop release archive.
type PackageMetadata struct {
	SchemaVersion string `json:"schema_version"`
	Version       string `json:"version"`
	Commit        string `json:"commit,omitempty"`
	GOOS          string `json:"goos"`
	GOARCH        string `json:"goarch"`
	BinaryName    string `json:"binary_name"`
	BinaryBytes   int64  `json:"binary_bytes"`
	BinarySHA256  string `json:"binary_sha256"`
	CodeSigned    bool   `json:"code_signed"`
	Notarized     bool   `json:"notarized"`
	AutoUpdate    bool   `json:"auto_update"`
}

// PackageChecksumEntry binds an archive filename to its SHA-256 digest.
type PackageChecksumEntry struct {
	Filename string `json:"filename"`
	SHA256   string `json:"sha256"`
	Bytes    int64  `json:"bytes"`
}

// ReleaseBundleReport summarizes a generated deterministic release bundle.
type ReleaseBundleReport struct {
	SchemaVersion string                 `json:"schema_version"`
	OutDir        string                 `json:"out_dir"`
	Version       string                 `json:"version"`
	Commit        string                 `json:"commit,omitempty"`
	ChecksumsFile string                 `json:"checksums_file"`
	Archives      []PackageChecksumEntry `json:"archives"`
	CodeSigned    bool                   `json:"code_signed"`
	Notarized     bool                   `json:"notarized"`
	AutoUpdate    bool                   `json:"auto_update"`
}

// DefaultBinaryName returns the primary installed/packaged binary filename.
func DefaultBinaryName(goos string) string {
	if goos == "windows" {
		return "OpenAgentDesktop.exe"
	}
	return "cc-desktop"
}

// SecondaryBinaryName returns the optional CLI alias binary filename.
func SecondaryBinaryName(goos string) string {
	if goos == "windows" {
		return "cc-desktop.exe"
	}
	return "cc-desktop"
}

func joinTargetOSPath(goos string, parts ...string) string {
	sep := "/"
	if goos == "windows" {
		sep = `\`
	}
	var cleaned []string
	preserveRootSlash := false
	for _, raw := range parts {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if len(cleaned) == 0 && goos != "windows" && strings.HasPrefix(trimmed, "/") {
			preserveRootSlash = true
		}
		var norm string
		if goos == "windows" {
			norm = strings.ReplaceAll(trimmed, "/", `\`)
		} else {
			norm = strings.ReplaceAll(trimmed, `\`, "/")
		}
		if len(cleaned) == 0 {
			norm = strings.TrimRight(norm, `/\`)
		} else {
			norm = strings.Trim(norm, `/\`)
		}
		if norm != "" {
			cleaned = append(cleaned, norm)
		}
	}
	joined := strings.Join(cleaned, sep)
	if preserveRootSlash && !strings.HasPrefix(joined, "/") {
		return "/" + joined
	}
	return joined
}

// DefaultInstallDirFor computes the user-scoped installation directory for goos.
func DefaultInstallDirFor(goos, homeDir, localAppData string) (string, error) {
	if goos == "windows" {
		base := strings.TrimSpace(localAppData)
		if base == "" {
			if strings.TrimSpace(homeDir) == "" {
				return "", errors.New("cannot determine Windows install directory: LOCALAPPDATA and HOME are empty")
			}
			base = joinTargetOSPath(goos, homeDir, "AppData", "Local")
		}
		return joinTargetOSPath(goos, base, "Programs", "OpenAgentDesktop"), nil
	}
	if strings.TrimSpace(homeDir) == "" {
		return "", errors.New("cannot determine POSIX install directory: home directory is empty")
	}
	return joinTargetOSPath(goos, homeDir, ".local", "share", "openagent-desktop", "bin"), nil
}

// DefaultInstallDir returns the user-scoped install directory for the current host.
func DefaultInstallDir() (string, error) {
	home, _ := os.UserHomeDir()
	return DefaultInstallDirFor(runtime.GOOS, home, os.Getenv("LOCALAPPDATA"))
}

func validateSafeTargetDir(dir, label string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return "", fmt.Errorf("%s is required", label)
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", fmt.Errorf("invalid control character in %s", label)
	}
	if !filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("%s must be an absolute path: %q", label, trimmed)
	}
	clean := filepath.Clean(trimmed)
	if filepath.Dir(clean) == clean {
		return "", fmt.Errorf("%s must not be a filesystem root: %q", label, clean)
	}
	return clean, nil
}

func detectBuildCommit() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && strings.TrimSpace(s.Value) != "" {
			return strings.TrimSpace(s.Value)
		}
	}
	return ""
}

func hashFileSHA256(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func copyExecutableAtomic(srcPath, dstPath string) (int64, string, error) {
	srcInfo, err := os.Stat(srcPath)
	if err != nil {
		return 0, "", err
	}
	if !srcInfo.Mode().IsRegular() {
		return 0, "", fmt.Errorf("source binary is not a regular file: %s", srcPath)
	}
	if dstInfo, statErr := os.Stat(dstPath); statErr == nil && os.SameFile(srcInfo, dstInfo) {
		return hashFileSHA256(srcPath)
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return 0, "", err
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = src.Close() }()

	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".tmp-install-*")
	if err != nil {
		return 0, "", err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), src)
	if err != nil {
		_ = tmp.Close()
		return 0, "", err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return 0, "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return 0, "", err
	}
	if err := tmp.Close(); err != nil {
		return 0, "", err
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		return 0, "", err
	}
	cleanup = false
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func writeFileAtomicMode(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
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
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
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

// InstallDesktopBinary installs the desktop binary atomically into a user-scoped
// directory, refusing to overwrite while a companion instance is live unless
// StopRunning is true.
func InstallDesktopBinary(ctx context.Context, opts InstallOptions) (InstallManifest, error) {
	installDir, err := validateSafeTargetDir(opts.InstallDir, "install-dir")
	if err != nil {
		return InstallManifest{}, err
	}
	var binDir string
	if strings.TrimSpace(opts.BinDir) != "" {
		binDir, err = validateSafeTargetDir(opts.BinDir, "bin-dir")
		if err != nil {
			return InstallManifest{}, err
		}
	}
	goos := strings.TrimSpace(opts.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.TrimSpace(opts.GOARCH)
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if opts.ConfigDir != "" {
		live, pErr := ProbeRunningInstance(ctx, opts.ConfigDir)
		if pErr != nil {
			return InstallManifest{}, fmt.Errorf("check running instance: %w", pErr)
		}
		if live != nil {
			if !opts.StopRunning {
				return InstallManifest{}, fmt.Errorf("desktop companion is currently running (pid=%d host=%s); re-run with -stop-running or stop it first", live.PID, live.Host)
			}
			if _, sErr := RequestInstanceShutdown(ctx, opts.ConfigDir); sErr != nil {
				return InstallManifest{}, fmt.Errorf("stop running instance before install: %w", sErr)
			}
		}
	}
	src := strings.TrimSpace(opts.SourceBinary)
	if src == "" {
		src, err = os.Executable()
		if err != nil {
			return InstallManifest{}, fmt.Errorf("locate executable: %w", err)
		}
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		return InstallManifest{}, fmt.Errorf("stat source binary: %w", err)
	}
	if !srcInfo.Mode().IsRegular() {
		return InstallManifest{}, fmt.Errorf("source binary is not a regular file: %s", src)
	}

	primaryPath := filepath.Join(installDir, DefaultBinaryName(goos))
	nBytes, digest, err := copyExecutableAtomic(src, primaryPath)
	if err != nil {
		return InstallManifest{}, err
	}

	var secondaryPath string
	if binDir != "" {
		secondaryPath = filepath.Join(binDir, SecondaryBinaryName(goos))
		if _, _, err := copyExecutableAtomic(src, secondaryPath); err != nil {
			return InstallManifest{}, err
		}
	}

	commit := strings.TrimSpace(opts.Commit)
	if commit == "" {
		commit = detectBuildCommit()
	}
	goVersion := strings.TrimSpace(opts.GoVersion)
	if goVersion == "" {
		goVersion = runtime.Version()
	}

	manifest := InstallManifest{
		SchemaVersion:    InstallManifestSchema,
		GOOS:             goos,
		GOARCH:           goarch,
		GoVersion:        goVersion,
		Commit:           commit,
		BinaryPath:       primaryPath,
		BinaryBytes:      nBytes,
		BinarySHA256:     digest,
		SecondaryBinPath: secondaryPath,
		InstalledAt:      time.Now().UTC().Format(time.RFC3339),
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return InstallManifest{}, err
	}
	if err := writeFileAtomic0600(filepath.Join(installDir, installManifestName), append(raw, '\n')); err != nil {
		return InstallManifest{}, err
	}
	return manifest, nil
}

func isAllowedSecondaryBinaryName(name string) bool {
	return name == "cc-desktop" || name == "cc-desktop.exe"
}

func removeIfExists(path string, removed *[]string) error {
	if path == "" {
		return nil
	}
	err := os.Remove(path)
	if err == nil {
		*removed = append(*removed, path)
		return nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// UninstallDesktopBinary removes only known desktop binaries and manifest files,
// preserving unrelated user files and preserving configDir unless purgeConfig is true.
func UninstallDesktopBinary(ctx context.Context, configDir, installDir, binDir string, purgeConfig bool) (UninstallReport, error) {
	safeInstallDir, err := validateSafeTargetDir(installDir, "install-dir")
	if err != nil {
		return UninstallReport{}, err
	}
	report := UninstallReport{
		OK:           true,
		InstallDir:   safeInstallDir,
		RemovedFiles: []string{},
	}
	if strings.TrimSpace(configDir) != "" {
		stopped, sErr := RequestInstanceShutdown(ctx, configDir)
		if sErr != nil {
			return UninstallReport{}, sErr
		}
		report.StoppedInstance = stopped
	}

	manifestPath := filepath.Join(safeInstallDir, installManifestName)
	var manifestSecondary string
	if raw, rErr := os.ReadFile(manifestPath); rErr == nil {
		var m InstallManifest
		if json.Unmarshal(raw, &m) == nil && m.SecondaryBinPath != "" && filepath.IsAbs(m.SecondaryBinPath) {
			if isAllowedSecondaryBinaryName(filepath.Base(m.SecondaryBinPath)) {
				manifestSecondary = filepath.Clean(m.SecondaryBinPath)
			}
		}
	}

	for _, name := range []string{"OpenAgentDesktop.exe", "cc-desktop", installManifestName} {
		if err := removeIfExists(filepath.Join(safeInstallDir, name), &report.RemovedFiles); err != nil {
			return UninstallReport{}, err
		}
	}
	seenSecondary := map[string]bool{}
	if manifestSecondary != "" {
		seenSecondary[manifestSecondary] = true
		if err := removeIfExists(manifestSecondary, &report.RemovedFiles); err != nil {
			return UninstallReport{}, err
		}
	}
	if strings.TrimSpace(binDir) != "" {
		safeBinDir, err := validateSafeTargetDir(binDir, "bin-dir")
		if err != nil {
			return UninstallReport{}, err
		}
		sec := filepath.Join(safeBinDir, SecondaryBinaryName(runtime.GOOS))
		if !seenSecondary[sec] {
			if err := removeIfExists(sec, &report.RemovedFiles); err != nil {
				return UninstallReport{}, err
			}
		}
	}
	// Only remove installDir when empty so unrelated user files are never deleted.
	if err := os.Remove(safeInstallDir); err == nil {
		report.RemovedFiles = append(report.RemovedFiles, safeInstallDir)
	}

	if purgeConfig && strings.TrimSpace(configDir) != "" {
		safeCfg, err := validateSafeTargetDir(configDir, "config-dir")
		if err != nil {
			return UninstallReport{}, err
		}
		for _, name := range []string{
			profilesFileName,
			activeProfileFileName,
			instanceFileName,
			posixKeyFile,
			posixVaultFile,
			"vault.dpapi.json",
		} {
			if err := removeIfExists(filepath.Join(safeCfg, name), &report.RemovedFiles); err != nil {
				return UninstallReport{}, err
			}
		}
		vaultDir := filepath.Join(safeCfg, "vault")
		if entries, err := os.ReadDir(vaultDir); err == nil {
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(e.Name(), ".enc") {
					if err := removeIfExists(filepath.Join(vaultDir, e.Name()), &report.RemovedFiles); err != nil {
						return UninstallReport{}, err
					}
				}
			}
			if err := os.Remove(vaultDir); err == nil {
				report.RemovedFiles = append(report.RemovedFiles, vaultDir)
			}
		}
		winProfileDir := filepath.Join(safeCfg, "window-profile")
		if _, err := os.Stat(winProfileDir); err == nil {
			if err := os.RemoveAll(winProfileDir); err != nil {
				return UninstallReport{}, err
			}
			report.RemovedFiles = append(report.RemovedFiles, winProfileDir)
		}
		if err := os.Remove(safeCfg); err == nil {
			report.RemovedFiles = append(report.RemovedFiles, safeCfg)
		}
		report.PurgedConfig = true
	}
	return report, nil
}

type archiveEntry struct {
	name string
	mode int64
	data []byte
}

func writeDeterministicZip(outPath string, entries []archiveEntry) error {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		fh := &zip.FileHeader{
			Name:     entry.name,
			Method:   zip.Deflate,
			Modified: deterministicArchiveTime,
		}
		fh.SetMode(os.FileMode(entry.mode))
		w, err := zw.CreateHeader(fh)
		if err != nil {
			_ = zw.Close()
			return err
		}
		if _, err := w.Write(entry.data); err != nil {
			_ = zw.Close()
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return writeFileAtomicMode(outPath, buf.Bytes(), 0o644)
}

func writeDeterministicTarGz(outPath string, entries []archiveEntry) error {
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return err
	}
	gw.Header.ModTime = time.Time{}
	gw.Header.OS = 255
	tw := tar.NewWriter(gw)
	for _, entry := range entries {
		hdr := &tar.Header{
			Format:   tar.FormatUSTAR,
			Name:     entry.name,
			Mode:     entry.mode,
			Size:     int64(len(entry.data)),
			ModTime:  deterministicArchiveTime,
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = tw.Close()
			_ = gw.Close()
			return err
		}
		if _, err := tw.Write(entry.data); err != nil {
			_ = tw.Close()
			_ = gw.Close()
			return err
		}
	}
	if err := tw.Close(); err != nil {
		_ = gw.Close()
		return err
	}
	if err := gw.Close(); err != nil {
		return err
	}
	return writeFileAtomicMode(outPath, buf.Bytes(), 0o644)
}

// BuildReleaseBundle creates deterministic unsigned release archives (.zip for
// Windows, .tar.gz for POSIX) and a SHA256SUMS manifest.
func BuildReleaseBundle(outDir, version, commit, readmePath, licensePath string, targets []PackageTarget) (ReleaseBundleReport, error) {
	safeOutDir, err := validateSafeTargetDir(outDir, "out-dir")
	if err != nil {
		return ReleaseBundleReport{}, err
	}
	cleanVer := strings.TrimSpace(version)
	if cleanVer == "" || cleanVer == "." || cleanVer == ".." || !validVersionPattern.MatchString(cleanVer) {
		return ReleaseBundleReport{}, fmt.Errorf("invalid package version: %q", version)
	}
	if len(targets) == 0 {
		return ReleaseBundleReport{}, errors.New("at least one package target is required")
	}
	var readmeData, licenseData []byte
	if strings.TrimSpace(readmePath) != "" {
		readmeData, err = os.ReadFile(readmePath)
		if err != nil {
			return ReleaseBundleReport{}, fmt.Errorf("read readme: %w", err)
		}
	}
	if strings.TrimSpace(licensePath) != "" {
		licenseData, err = os.ReadFile(licensePath)
		if err != nil {
			return ReleaseBundleReport{}, fmt.Errorf("read license: %w", err)
		}
	}
	if err := os.MkdirAll(safeOutDir, 0o755); err != nil {
		return ReleaseBundleReport{}, err
	}

	seenArchives := map[string]bool{}
	archives := make([]PackageChecksumEntry, 0, len(targets))
	cleanCommit := strings.TrimSpace(commit)

	for _, t := range targets {
		goos := strings.ToLower(strings.TrimSpace(t.GOOS))
		goarch := strings.ToLower(strings.TrimSpace(t.GOARCH))
		if !validPlatformToken.MatchString(goos) || !validPlatformToken.MatchString(goarch) {
			return ReleaseBundleReport{}, fmt.Errorf("invalid target platform: %s/%s", t.GOOS, t.GOARCH)
		}
		info, err := os.Stat(t.BinaryPath)
		if err != nil {
			return ReleaseBundleReport{}, fmt.Errorf("stat binary for %s/%s: %w", goos, goarch, err)
		}
		if !info.Mode().IsRegular() {
			return ReleaseBundleReport{}, fmt.Errorf("target binary is not a regular file: %s", t.BinaryPath)
		}
		binData, err := os.ReadFile(t.BinaryPath)
		if err != nil {
			return ReleaseBundleReport{}, err
		}
		binSum := sha256.Sum256(binData)
		binName := DefaultBinaryName(goos)
		rootName := fmt.Sprintf("cc-desktop-%s-%s-%s", cleanVer, goos, goarch)
		ext := ".tar.gz"
		if goos == "windows" {
			ext = ".zip"
		}
		archiveName := rootName + ext
		if seenArchives[archiveName] {
			return ReleaseBundleReport{}, fmt.Errorf("duplicate package target archive: %s", archiveName)
		}
		seenArchives[archiveName] = true

		meta := PackageMetadata{
			SchemaVersion: PackageMetadataSchema,
			Version:       cleanVer,
			Commit:        cleanCommit,
			GOOS:          goos,
			GOARCH:        goarch,
			BinaryName:    binName,
			BinaryBytes:   int64(len(binData)),
			BinarySHA256:  hex.EncodeToString(binSum[:]),
			CodeSigned:    false,
			Notarized:     false,
			AutoUpdate:    false,
		}
		metaBytes, err := json.MarshalIndent(meta, "", "  ")
		if err != nil {
			return ReleaseBundleReport{}, err
		}
		metaBytes = append(metaBytes, '\n')

		entries := []archiveEntry{
			{name: rootName + "/" + binName, mode: 0o755, data: binData},
		}
		if len(licenseData) > 0 {
			entries = append(entries, archiveEntry{name: rootName + "/LICENSE", mode: 0o644, data: licenseData})
		}
		if len(readmeData) > 0 {
			entries = append(entries, archiveEntry{name: rootName + "/README.md", mode: 0o644, data: readmeData})
		}
		entries = append(entries, archiveEntry{name: rootName + "/package-metadata.json", mode: 0o644, data: metaBytes})
		sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })

		archivePath := filepath.Join(safeOutDir, archiveName)
		if goos == "windows" {
			err = writeDeterministicZip(archivePath, entries)
		} else {
			err = writeDeterministicTarGz(archivePath, entries)
		}
		if err != nil {
			return ReleaseBundleReport{}, err
		}
		size, digest, err := hashFileSHA256(archivePath)
		if err != nil {
			return ReleaseBundleReport{}, err
		}
		archives = append(archives, PackageChecksumEntry{
			Filename: archiveName,
			SHA256:   digest,
			Bytes:    size,
		})
	}

	sort.Slice(archives, func(i, j int) bool { return archives[i].Filename < archives[j].Filename })
	var sumBuf strings.Builder
	for _, a := range archives {
		sumBuf.WriteString(a.SHA256)
		sumBuf.WriteString("  ")
		sumBuf.WriteString(a.Filename)
		sumBuf.WriteByte('\n')
	}
	checksumsPath := filepath.Join(safeOutDir, checksumsFileName)
	if err := writeFileAtomicMode(checksumsPath, []byte(sumBuf.String()), 0o644); err != nil {
		return ReleaseBundleReport{}, err
	}
	if _, err := VerifyReleaseChecksums(safeOutDir); err != nil {
		return ReleaseBundleReport{}, err
	}
	return ReleaseBundleReport{
		SchemaVersion: PackageMetadataSchema,
		OutDir:        safeOutDir,
		Version:       cleanVer,
		Commit:        cleanCommit,
		ChecksumsFile: checksumsPath,
		Archives:      archives,
		CodeSigned:    false,
		Notarized:     false,
		AutoUpdate:    false,
	}, nil
}

// VerifyReleaseChecksums verifies SHA256SUMS fail-closed: rejecting malformed
// lines, path traversal, duplicates, missing files, hash mismatches, and any
// unlisted .zip or .tar.gz archive in outDir.
func VerifyReleaseChecksums(outDir string) ([]PackageChecksumEntry, error) {
	safeOutDir, err := validateSafeTargetDir(outDir, "out-dir")
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(safeOutDir, checksumsFileName))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", checksumsFileName, err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\r\n"), "\n")
	if len(lines) == 0 || (len(lines) == 1 && strings.TrimSpace(lines[0]) == "") {
		return nil, errors.New("SHA256SUMS is empty")
	}
	listed := map[string]bool{}
	entries := make([]PackageChecksumEntry, 0, len(lines))
	for i, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			return nil, fmt.Errorf("SHA256SUMS line %d is empty", i+1)
		}
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("SHA256SUMS line %d is malformed", i+1)
		}
		wantHash, name := parts[0], parts[1]
		if !validSHA256HexPattern.MatchString(wantHash) {
			return nil, fmt.Errorf("SHA256SUMS line %d has invalid sha256 digest", i+1)
		}
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
			return nil, fmt.Errorf("SHA256SUMS line %d has unsafe filename %q", i+1, name)
		}
		if listed[name] {
			return nil, fmt.Errorf("SHA256SUMS contains duplicate entry %q", name)
		}
		listed[name] = true
		fullPath := filepath.Join(safeOutDir, name)
		info, err := os.Stat(fullPath)
		if err != nil {
			return nil, fmt.Errorf("SHA256SUMS entry %q missing: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("SHA256SUMS entry %q is not a regular file", name)
		}
		size, gotHash, err := hashFileSHA256(fullPath)
		if err != nil {
			return nil, err
		}
		if gotHash != wantHash {
			return nil, fmt.Errorf("SHA256 mismatch for %q: got %s want %s", name, gotHash, wantHash)
		}
		entries = append(entries, PackageChecksumEntry{
			Filename: name,
			SHA256:   gotHash,
			Bytes:    size,
		})
	}
	dirEntries, err := os.ReadDir(safeOutDir)
	if err != nil {
		return nil, err
	}
	for _, de := range dirEntries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if (strings.HasSuffix(name, ".zip") || strings.HasSuffix(name, ".tar.gz")) && !listed[name] {
			return nil, fmt.Errorf("unlisted archive present in output directory: %s", name)
		}
	}
	return entries, nil
}
