// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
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
//
// SPDX-License-Identifier: Apache-2.0

package commandcenter

// capabilityObjectiveAccepted is a conservative statistics classifier, not the
// task state machine or review gate. Its input must come from the platform's
// persisted facts, never from a worker report. A completed task contributes to
// the objective-acceptance numerator only if its current artifact identity,
// verified bytes, latest objective verifier result and human review agree.
func capabilityObjectiveAccepted(task Task, evidence ObjectiveEvidenceTier) bool {
	if task.State != Completed || task.ArtifactVersion <= 0 || !validHash(task.ArtifactHash) || evidence.Trust != TrustObjectiveEvidence {
		return false
	}
	contentOK := false
	for _, artifact := range evidence.VerifiedArtifacts {
		if artifact.ArtifactVersion == task.ArtifactVersion && artifact.Hash == task.ArtifactHash {
			if artifact.Trust != TrustObjectiveEvidence || !artifact.DigestMatches || artifact.ContentType != "application/octet-stream" || artifact.Size < 0 || artifact.Size > MaxArtifactContentBytes {
				return false
			}
			contentOK = true
		}
	}
	if !contentOK {
		return false
	}
	var latest *VerificationRecord
	for i := range evidence.Verifications {
		verification := &evidence.Verifications[i]
		if verification.ArtifactVersion != task.ArtifactVersion || verification.ArtifactHash != task.ArtifactHash {
			continue
		}
		if verification.Sequence <= 0 || (latest != nil && verification.Sequence == latest.Sequence) {
			return false
		}
		if latest == nil || verification.Sequence > latest.Sequence {
			latest = verification
		}
	}
	if latest == nil || !latest.Passed || !validID(latest.VerifierActor) {
		return false
	}
	// Merely matching words in Agent evidence is a platform record of a
	// claim check, not an independent validation of the delivered content.
	objectiveCheck := false
	for _, check := range latest.Checks {
		if !check.Passed {
			return false
		}
		if check.Name == "artifact_content" || check.Name == "adapter_check" {
			objectiveCheck = true
		}
	}
	if !objectiveCheck {
		return false
	}
	approved := false
	for _, review := range evidence.Reviews {
		if review.ArtifactVersion == task.ArtifactVersion && review.ArtifactHash == task.ArtifactHash {
			if approved || !review.Approved || review.Source != "human_review" || !validID(review.ReviewerID) {
				return false
			}
			approved = true
		}
	}
	return approved
}
