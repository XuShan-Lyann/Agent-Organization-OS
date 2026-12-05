// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

// Command ccrelease-evidence verifies release metadata, the exact downloaded
// artifact ZIP bytes, and the JSONL evidence inside those same bytes. It does
// not fetch artifacts, authenticate their source, or execute the tests again.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	raceArchiveName    = "command-center-race-evidence"
	browserArchiveName = "command-center-browser-evidence"
	maxArchiveBytes    = 64 << 20
	maxLogBytes        = 64 << 20
)

type releaseArtifact struct {
	Name        string `json:"name"`
	ID          int64  `json:"id"`
	RunID       int64  `json:"run_id"`
	SizeInBytes int64  `json:"size_in_bytes"`
	Digest      string `json:"digest"`
}

// This is the output of the existing metadata validator, not raw GitHub input.
type releaseMetadata struct {
	Schema                   string            `json:"schema"`
	MetadataConsistent       bool              `json:"metadata_consistent"`
	ArtifactContentsVerified bool              `json:"artifact_contents_verified"`
	Candidate                json.RawMessage   `json:"candidate"`
	Workflows                []json.RawMessage `json:"workflows"`
	Artifacts                []releaseArtifact `json:"artifacts"`
}

type artifactEvidence struct {
	releaseArtifact
	VerifiedFromFile bool            `json:"verified_from_file"`
	RunnerEvidence   json.RawMessage `json:"runner_evidence"`
}

type releaseEvidenceReport struct {
	Schema                    string             `json:"schema"`
	MetadataConsistent        bool               `json:"metadata_consistent"`
	ArtifactContentsVerified  bool               `json:"artifact_contents_verified"`
	RunnerEvidenceVerified    bool               `json:"runner_evidence_verified"`
	InputAuthenticityVerified bool               `json:"input_authenticity_verified"`
	Candidate                 json.RawMessage    `json:"candidate"`
	Workflows                 []json.RawMessage  `json:"workflows"`
	Artifacts                 []artifactEvidence `json:"artifacts"`
}

type evidenceVerifier func(artifactName string, log []byte) (json.RawMessage, error)

func expectedMember(name string) string {
	switch name {
	case raceArchiveName:
		return "command-center-race.jsonl"
	case browserArchiveName:
		return "command-center-browser.jsonl"
	default:
		return ""
	}
}

func isJSONObject(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed)
}

func validDigest(digest string) bool {
	hexDigest, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(hexDigest) != 64 || strings.ToLower(hexDigest) != hexDigest {
		return false
	}
	_, err := hex.DecodeString(hexDigest)
	return err == nil
}

func verifyReleaseBundle(metadata releaseMetadata, artifactsDir string, verify evidenceVerifier) (releaseEvidenceReport, error) {
	if metadata.Schema != "openagent.release-metadata/v2" || !metadata.MetadataConsistent ||
		metadata.ArtifactContentsVerified || !isJSONObject(metadata.Candidate) || len(metadata.Workflows) != 4 ||
		len(metadata.Artifacts) != 2 || verify == nil {
		return releaseEvidenceReport{}, fmt.Errorf("missing complete four-workflow metadata report")
	}
	for _, workflow := range metadata.Workflows {
		if !isJSONObject(workflow) {
			return releaseEvidenceReport{}, fmt.Errorf("invalid workflow metadata report")
		}
	}
	names := make(map[string]bool)
	ids := make(map[int64]bool)
	runs := make(map[int64]bool)
	for _, artifact := range metadata.Artifacts {
		if expectedMember(artifact.Name) == "" || names[artifact.Name] || artifact.ID <= 0 || ids[artifact.ID] ||
			artifact.RunID <= 0 || runs[artifact.RunID] || !validDigest(artifact.Digest) ||
			artifact.SizeInBytes <= 0 || artifact.SizeInBytes > maxArchiveBytes {
			return releaseEvidenceReport{}, fmt.Errorf("invalid or duplicate artifact identity, digest or bounded size")
		}
		names[artifact.Name] = true
		ids[artifact.ID] = true
		runs[artifact.RunID] = true
	}
	// Check both archives before invoking either parser. Each parser receives
	// the member from the same byte buffer whose digest was verified, not a
	// separately extracted or operator-selected log file.
	logs := make([][]byte, len(metadata.Artifacts))
	for i, artifact := range metadata.Artifacts {
		data, err := readVerifiedArchive(artifactsDir, artifact)
		if err != nil {
			return releaseEvidenceReport{}, fmt.Errorf("%s: %w", artifact.Name, err)
		}
		logs[i], err = readZIPLog(data, expectedMember(artifact.Name), maxLogBytes)
		if err != nil {
			return releaseEvidenceReport{}, fmt.Errorf("%s: %w", artifact.Name, err)
		}
	}
	artifacts := make([]artifactEvidence, 0, len(metadata.Artifacts))
	for i, artifact := range metadata.Artifacts {
		result, err := verify(artifact.Name, logs[i])
		if err != nil {
			return releaseEvidenceReport{}, fmt.Errorf("%s: runner evidence rejected: %w", artifact.Name, err)
		}
		if !isJSONObject(result) {
			return releaseEvidenceReport{}, fmt.Errorf("%s: missing runner evidence report", artifact.Name)
		}
		artifacts = append(artifacts, artifactEvidence{releaseArtifact: artifact, VerifiedFromFile: true, RunnerEvidence: result})
	}
	return releaseEvidenceReport{
		Schema: "openagent.release-evidence/v1", MetadataConsistent: true, ArtifactContentsVerified: true,
		RunnerEvidenceVerified: true, InputAuthenticityVerified: false, Candidate: metadata.Candidate,
		Workflows: metadata.Workflows, Artifacts: artifacts,
	}, nil
}

func readVerifiedArchive(dir string, artifact releaseArtifact) ([]byte, error) {
	path := filepath.Join(dir, artifact.Name+".zip")
	before, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("read archive metadata: %w", err)
	}
	if !before.Mode().IsRegular() || before.Size() != artifact.SizeInBytes {
		return nil, fmt.Errorf("archive must be a regular file with the expected size")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) || after.Size() != artifact.SizeInBytes {
		return nil, fmt.Errorf("archive file changed between inspection and open")
	}
	data, err := io.ReadAll(io.LimitReader(file, artifact.SizeInBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read archive: %w", err)
	}
	if int64(len(data)) != artifact.SizeInBytes {
		return nil, fmt.Errorf("archive size mismatch")
	}
	if fmt.Sprintf("sha256:%x", sha256.Sum256(data)) != artifact.Digest {
		return nil, fmt.Errorf("archive SHA-256 mismatch")
	}
	return data, nil
}

func readZIPLog(data []byte, expected string, limit int64) ([]byte, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("invalid archive: %w", err)
	}
	if len(archive.File) != 1 {
		return nil, fmt.Errorf("archive must contain exactly one member")
	}
	entry := archive.File[0]
	if entry.Name != expected || !entry.Mode().IsRegular() || entry.Flags&1 != 0 ||
		(entry.Method != zip.Store && entry.Method != zip.Deflate) {
		return nil, fmt.Errorf("archive must contain the expected regular, unencrypted JSONL member")
	}
	if limit <= 0 || entry.UncompressedSize64 == 0 || entry.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("JSONL member is empty or exceeds the size limit")
	}
	reader, err := entry.Open()
	if err != nil {
		return nil, fmt.Errorf("open JSONL member: %w", err)
	}
	defer reader.Close()
	// Read to EOF (including the ZIP reader's checksum verification), with a
	// bounded reader rather than trusting the archive's declared member size.
	log, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read JSONL member: %w", err)
	}
	if int64(len(log)) > limit || uint64(len(log)) != entry.UncompressedSize64 || !utf8.Valid(log) {
		return nil, fmt.Errorf("invalid JSONL member length or UTF-8")
	}
	return log, nil
}

func runCommand(ctx context.Context, root string, input io.Reader, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = root
	cmd.Stdin = input
	cmd.WaitDelay = 5 * time.Second
	if name == "go" {
		// The race parser is standard-library-only. Never fetch a toolchain or
		// dependencies during offline evidence verification.
		cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")
	}
	output, err := cmd.Output()
	if err != nil {
		// Don't echo raw parser stderr or CI log contents into a release report.
		return nil, fmt.Errorf("local %s verifier failed: %w", name, err)
	}
	return output, nil
}

func verifyRunnerLog(ctx context.Context, root, name string, log []byte) (json.RawMessage, error) {
	var output []byte
	var err error
	switch name {
	case raceArchiveName:
		output, err = runCommand(ctx, root, bytes.NewReader(log), "go", "run", "./tools/ccrace-evidence", "-")
	case browserArchiveName:
		output, err = runCommand(ctx, root, bytes.NewReader(log), "node", "web/scripts/check-command-center-browser-evidence.mjs", "-")
		if err == nil {
			var ok bool
			output, ok = bytes.CutPrefix(output, []byte("Browser acceptance: "))
			if !ok {
				return nil, fmt.Errorf("missing browser acceptance report")
			}
		}
	default:
		return nil, fmt.Errorf("unknown runner evidence type")
	}
	if err != nil {
		return nil, err
	}
	return json.RawMessage(bytes.TrimSpace(output)), nil
}

func run(ctx context.Context, root string, args []string, input io.Reader, output io.Writer) error {
	if len(args) != 2 || strings.TrimSpace(args[1]) == "" {
		return fmt.Errorf("usage: go run ./tools/ccrelease-evidence <manifest.json|-> <artifacts-dir>")
	}
	var manifestInput io.Reader
	if args[0] == "-" {
		manifestInput = input
	}
	data, err := runCommand(ctx, root, manifestInput, "node", "web/scripts/check-command-center-release-metadata.mjs", args[0])
	if err != nil {
		return fmt.Errorf("release metadata rejected: %w", err)
	}
	var metadata releaseMetadata
	if err := json.Unmarshal(data, &metadata); err != nil {
		return fmt.Errorf("invalid release metadata report: %w", err)
	}
	report, err := verifyReleaseBundle(metadata, args[1], func(name string, log []byte) (json.RawMessage, error) {
		return verifyRunnerLog(ctx, root, name, log)
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(report)
}

func main() {
	root, err := os.Getwd()
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		err = run(ctx, root, os.Args[1:], os.Stdin, os.Stdout)
		cancel()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Release evidence rejected:", err)
		os.Exit(1)
	}
}
