// Copyright 2023 The OpenAgent Authors. All Rights Reserved.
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

//go:build !skipCi
// +build !skipCi

package audio

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestGetAudioFromVideo exercises the real ffmpeg extraction path with a
// synthetic one-second clip. It skips when ffmpeg is not installed. The
// previous version called a manual example that read a hard-coded developer
// temp path, so it could never pass on another machine and failed with
// "ffmpeg not found" instead of a named skip.
func TestGetAudioFromVideo(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skipf("ffmpeg is not installed or not on PATH: %v", err)
	}

	dir := t.TempDir()
	inputPath := filepath.Join(dir, "sample.mp4")
	cmd := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=duration=1:size=128x128:rate=10",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
		"-shortest", "-pix_fmt", "yuv420p", inputPath,
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to synthesize the sample video: %v\n%s", err, output)
	}

	data, err := os.ReadFile(inputPath)
	if err != nil {
		t.Fatal(err)
	}

	audioBuffer, err := GetAudioFromVideo(bytes.NewBuffer(data))
	if err != nil {
		t.Fatalf("GetAudioFromVideo failed: %v", err)
	}
	if audioBuffer == nil || audioBuffer.Len() == 0 {
		t.Fatal("expected a non-empty MP3 output")
	}

	head := audioBuffer.Bytes()
	isID3 := bytes.HasPrefix(head, []byte("ID3"))
	isFrameSync := len(head) > 1 && head[0] == 0xFF && head[1]&0xE0 == 0xE0
	if !isID3 && !isFrameSync {
		t.Fatalf("output does not look like MP3: % x", head[:min(len(head), 8)])
	}
}
