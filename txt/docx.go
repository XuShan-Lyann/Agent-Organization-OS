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

package txt

import (
	"fmt"
	"strings"

	"github.com/the-open-agent/openagent/i18n"
	"github.com/the-open-agent/openagent/internal/docx"
)

func GetTextFromDocx(path string, lang string) (string, error) {
	if markitdownExists {
		return GetTextFromMarkitdown(path, lang)
	}

	paragraphs, err := docx.Open(path)
	if err != nil {
		return "", err
	}

	var text strings.Builder
	for _, para := range paragraphs {
		text.WriteString(para.Text)
		if para.Runs > 1 {
			text.WriteString("\n\n")
		} else {
			text.WriteString("\n")
		}
	}

	if text.Len() == 0 {
		return "", fmt.Errorf("%s", i18n.Translate(lang, "txt:.docx file is empty"))
	}

	return text.String(), nil
}
