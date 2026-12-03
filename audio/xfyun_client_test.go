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

// This test uploads audio to the iFlytek (Xfyun) transcription service. The
// credentials are compile-time constants that are empty in the repository and
// the sample file ../data/example.mp3 is not checked in, so the test can only
// run in a manually prepared environment. Keep it out of both the default and
// the CI build; enable it with -tags manual after filling in the credentials.
//
//go:build manual
// +build manual

package audio

import (
	"fmt"
	"testing"
)

func TestGetAudioText(t *testing.T) {
	segments, err := GetSegmentsFromAudio("../data/example.mp3", "en")
	if err != nil {
		panic(err)
	}

	fmt.Printf("%v\n", segments)
}
