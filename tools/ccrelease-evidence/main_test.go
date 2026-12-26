// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	fixtureRaceArchive           = "command-center-race-evidence"
	fixtureBrowserArchive        = "command-center-browser-evidence"
	fixtureLinuxIsolationArchive = "command-center-linux-isolation-evidence"
	fixtureRaceMember            = "command-center-race.jsonl"
	fixtureBrowserMember         = "command-center-browser.jsonl"
	fixtureLinuxIsolationMember  = "command-center-linux-isolation.jsonl"
	fixtureLinuxOSUserMember     = "command-center-linux-osuser-isolation.jsonl"
)

type fixtureMember struct {
	name string
	data string
	mode fs.FileMode
}

func makeZIP(t *testing.T, members ...fixtureMember) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, member := range members {
		h := &zip.FileHeader{Name: member.name, Method: zip.Deflate}
		if member.mode != 0 {
			h.SetMode(member.mode)
		}
		entry, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(member.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func setArchive(t *testing.T, dir string, artifact *releaseArtifact, content []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, artifact.Name+".zip"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	artifact.SizeInBytes = int64(len(content))
	artifact.Digest = fmt.Sprintf("sha256:%x", sha256.Sum256(content))
}

func fixtureBundle(t *testing.T) (releaseMetadata, string) {
	t.Helper()
	dir := t.TempDir()
	metadata := releaseMetadata{
		Schema: "openagent.release-metadata/v3", MetadataConsistent: true,
		Candidate: json.RawMessage(`{"repository":"synthetic/release","branch":"main","sha":"` + strings.Repeat("a", 64) + `"}`),
		Workflows: []json.RawMessage{
			json.RawMessage(`{"workflow":"build"}`),
			json.RawMessage(`{"workflow":"sdk-conformance"}`),
			json.RawMessage(`{"workflow":"command-center-browser"}`),
			json.RawMessage(`{"workflow":"dependency-audit"}`),
			json.RawMessage(`{"workflow":"command-center-linux-isolation"}`),
		},
		Artifacts: []releaseArtifact{
			{Name: fixtureRaceArchive, ID: 101, RunID: 201},
			{Name: fixtureBrowserArchive, ID: 102, RunID: 202},
			{Name: fixtureLinuxIsolationArchive, ID: 103, RunID: 205},
		},
	}
	setArchive(t, dir, &metadata.Artifacts[0], makeZIP(t, fixtureMember{name: fixtureRaceMember, data: "synthetic race events\n"}))
	setArchive(t, dir, &metadata.Artifacts[1], makeZIP(t, fixtureMember{name: fixtureBrowserMember, data: "synthetic browser events\n"}))
	setArchive(t, dir, &metadata.Artifacts[2], makeZIP(t,
		fixtureMember{name: fixtureLinuxIsolationMember, data: "synthetic linux isolation events\n"},
		fixtureMember{name: fixtureLinuxOSUserMember, data: "synthetic linux osuser events\n"},
	))
	return metadata, dir
}

func TestReleaseEvidenceBindsBothParsersToTheHashedArchives(t *testing.T) {
	metadata, dir := fixtureBundle(t)
	seen := map[string]string{}
	report, err := verifyReleaseBundle(metadata, dir, func(name string, logs map[string][]byte) (json.RawMessage, error) {
		for member, content := range logs {
			seen[name+"/"+member] = string(content)
		}
		return json.RawMessage(`{"synthetic_result":true}`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Schema != "openagent.release-evidence/v2" || !report.MetadataConsistent || !report.ArtifactContentsVerified || !report.RunnerEvidenceVerified {
		t.Fatalf("incomplete report: %+v", report)
	}
	if seen[fixtureRaceArchive+"/"+fixtureRaceMember] != "synthetic race events\n" ||
		seen[fixtureBrowserArchive+"/"+fixtureBrowserMember] != "synthetic browser events\n" ||
		seen[fixtureLinuxIsolationArchive+"/"+fixtureLinuxIsolationMember] != "synthetic linux isolation events\n" ||
		seen[fixtureLinuxIsolationArchive+"/"+fixtureLinuxOSUserMember] != "synthetic linux osuser events\n" ||
		len(seen) != 4 {
		t.Fatalf("parsers received incorrect bytes: %+v", seen)
	}
	if !bytes.Equal(report.Candidate, metadata.Candidate) || len(report.Workflows) != 5 || len(report.Artifacts) != 3 {
		t.Fatalf("missing candidate/workflow/artifacts in report: %+v", report)
	}
	for i, a := range report.Artifacts {
		if !a.VerifiedFromFile || a.releaseArtifact != metadata.Artifacts[i] || !json.Valid(a.RunnerEvidence) {
			t.Fatalf("incorrect artifact evidence: %+v", a)
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 3 {
		t.Fatalf("verification must not extract or modify the archives: %v, %v", files, err)
	}
}

func unexpectedParser(t *testing.T) evidenceVerifier {
	t.Helper()
	return func(name string, _ map[string][]byte) (json.RawMessage, error) {
		t.Errorf("unexpected parser invocation: %s", name)
		return nil, errors.New("unexpected parser invocation")
	}
}

func TestReleaseEvidenceRejectsIncompleteMetadataAndArtifactInventory(t *testing.T) {
	for name, mutate := range map[string]func(*releaseMetadata){
		"old schema v1":      func(m *releaseMetadata) { m.Schema = "openagent.release-metadata/v1" },
		"old schema v2":      func(m *releaseMetadata) { m.Schema = "openagent.release-metadata/v2" },
		"inconsistent":       func(m *releaseMetadata) { m.MetadataConsistent = false },
		"missing workflow":   func(m *releaseMetadata) { m.Workflows = m.Workflows[:4] },
		"missing candidate":  func(m *releaseMetadata) { m.Candidate = nil },
		"missing artifact":   func(m *releaseMetadata) { m.Artifacts = m.Artifacts[:2] },
		"duplicate artifact": func(m *releaseMetadata) { m.Artifacts[2] = m.Artifacts[0] },
		"unknown artifact":   func(m *releaseMetadata) { m.Artifacts[2].Name = "unrelated-evidence" },
	} {
		t.Run(name, func(t *testing.T) {
			m, dir := fixtureBundle(t)
			mutate(&m)
			if report, err := verifyReleaseBundle(m, dir, unexpectedParser(t)); err == nil || report.RunnerEvidenceVerified {
				t.Fatalf("accepted incomplete input: %+v, %v", report, err)
			}
		})
	}
}

func TestReleaseEvidenceRejectsMissingNonregularOrMismatchedArchiveBytes(t *testing.T) {
	for i, archive := range []string{fixtureRaceArchive, fixtureBrowserArchive, fixtureLinuxIsolationArchive} {
		for _, name := range []string{"missing", "directory", "size", "digest", "oversized"} {
			t.Run(archive+"/"+name, func(t *testing.T) {
				m, dir := fixtureBundle(t)
				a := &m.Artifacts[i]
				file := filepath.Join(dir, a.Name+".zip")
				switch name {
				case "missing", "directory":
					if err := os.Remove(file); err != nil {
						t.Fatal(err)
					}
					if name == "directory" {
						if err := os.Mkdir(file, 0o700); err != nil {
							t.Fatal(err)
						}
					}
				case "size":
					a.SizeInBytes++
				case "digest":
					a.Digest = "sha256:" + strings.Repeat("0", 64)
				case "oversized":
					a.SizeInBytes = 1 << 40
				}
				if report, err := verifyReleaseBundle(m, dir, unexpectedParser(t)); err == nil || report.ArtifactContentsVerified {
					t.Fatalf("accepted invalid archive: %+v, %v", report, err)
				}
			})
		}
	}
}

func TestReleaseEvidenceRejectsUnexpectedOrAmbiguousZIPMembers(t *testing.T) {
	for name, members := range map[string][]fixtureMember{
		"empty":      {},
		"wrong":      {{name: "other.jsonl", data: "synthetic"}},
		"nested":     {{name: "nested/" + fixtureRaceMember, data: "synthetic"}},
		"extra":      {{name: fixtureRaceMember, data: "synthetic"}, {name: "extra.jsonl", data: "synthetic"}},
		"duplicate":  {{name: fixtureRaceMember, data: "synthetic"}, {name: fixtureRaceMember, data: "synthetic"}},
		"nonregular": {{name: fixtureRaceMember, data: "synthetic", mode: fs.ModeSymlink | 0o777}},
	} {
		t.Run(name, func(t *testing.T) {
			m, dir := fixtureBundle(t)
			setArchive(t, dir, &m.Artifacts[0], makeZIP(t, members...))
			if report, err := verifyReleaseBundle(m, dir, unexpectedParser(t)); err == nil || report.RunnerEvidenceVerified {
				t.Fatalf("accepted invalid ZIP member inventory: %+v, %v", report, err)
			}
		})
	}
	// Matching bytes alone are not evidence that the file is a valid ZIP.
	m, dir := fixtureBundle(t)
	setArchive(t, dir, &m.Artifacts[0], []byte("not a zip"))
	if _, err := verifyReleaseBundle(m, dir, unexpectedParser(t)); err == nil {
		t.Fatal("accepted a non-ZIP payload with a matching digest")
	}
	// Multi-member Linux isolation ZIP must contain both exact members without duplicates or extras.
	for name, members := range map[string][]fixtureMember{
		"only one":  {{name: fixtureLinuxIsolationMember, data: "synthetic"}},
		"duplicate": {{name: fixtureLinuxIsolationMember, data: "synthetic"}, {name: fixtureLinuxIsolationMember, data: "synthetic"}},
		"extra":     {{name: fixtureLinuxIsolationMember, data: "synthetic"}, {name: fixtureLinuxOSUserMember, data: "synthetic"}, {name: "extra.jsonl", data: "synthetic"}},
	} {
		t.Run("linux/"+name, func(t *testing.T) {
			mb, d := fixtureBundle(t)
			setArchive(t, d, &mb.Artifacts[2], makeZIP(t, members...))
			if report, err := verifyReleaseBundle(mb, d, unexpectedParser(t)); err == nil || report.RunnerEvidenceVerified {
				t.Fatalf("accepted invalid linux isolation ZIP member inventory: %+v, %v", report, err)
			}
		})
	}
}

func TestReleaseEvidenceRejectsOversizeEmptyOrNonUTF8Log(t *testing.T) {
	for _, data := range []string{"123456789", "", "\xff"} {
		archive := makeZIP(t, fixtureMember{name: fixtureRaceMember, data: data})
		if _, err := readZIPLogs(archive, []string{fixtureRaceMember}, 8); err == nil {
			t.Fatalf("accepted invalid bounded JSONL content (%d bytes)", len(data))
		}
	}
	archive := makeZIP(t, fixtureMember{name: fixtureRaceMember, data: "12345678"})
	if logs, err := readZIPLogs(archive, []string{fixtureRaceMember}, 8); err != nil || string(logs[fixtureRaceMember]) != "12345678" {
		t.Fatalf("rejected evidence at the exact size limit: %q, %v", logs, err)
	}
}

func TestReleaseEvidenceChecksMemberChecksumEvenWhenTheArchiveDigestMatches(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	entry, err := w.CreateHeader(&zip.FileHeader{Name: fixtureBrowserMember, Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("synthetic stored JSONL content\n")
	if _, err := entry.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	archive := buf.Bytes()
	if logs, err := readZIPLogs(archive, []string{fixtureBrowserMember}, 1024); err != nil || !bytes.Equal(logs[fixtureBrowserMember], content) {
		t.Fatalf("valid stored member rejected: %v", err)
	}
	// Corrupt the test fixture's stored member while leaving its ZIP checksum
	// unchanged. A matching outer digest is insufficient for member validity.
	index := bytes.Index(archive, content)
	if index < 0 {
		t.Fatal("synthetic member bytes not found")
	}
	archive[index] ^= 1
	m, dir := fixtureBundle(t)
	setArchive(t, dir, &m.Artifacts[1], archive)
	if _, err := verifyReleaseBundle(m, dir, unexpectedParser(t)); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("expected member checksum rejection, got %v", err)
	}
}

func TestReleaseEvidenceReturnsNoSuccessWhenEitherParserFails(t *testing.T) {
	for _, failArtifact := range []string{fixtureRaceArchive, fixtureBrowserArchive, fixtureLinuxIsolationArchive} {
		m, dir := fixtureBundle(t)
		report, err := verifyReleaseBundle(m, dir, func(name string, _ map[string][]byte) (json.RawMessage, error) {
			if name == failArtifact {
				return nil, errors.New("synthetic incomplete test evidence")
			}
			return json.RawMessage(`{"synthetic_result":true}`), nil
		})
		if err == nil || !strings.Contains(err.Error(), failArtifact) || report.MetadataConsistent || report.ArtifactContentsVerified || report.RunnerEvidenceVerified {
			t.Fatalf("accepted a failed parser: %+v, %v", report, err)
		}
	}
	m, dir := fixtureBundle(t)
	if report, err := verifyReleaseBundle(m, dir, func(_ string, _ map[string][]byte) (json.RawMessage, error) {
		return json.RawMessage(`null`), nil
	}); err == nil || report.RunnerEvidenceVerified {
		t.Fatalf("accepted a missing parser report: %+v, %v", report, err)
	}
}
