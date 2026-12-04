// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package pipeline

import (
	"testing"

	"hanzo.ai/git/modules/git"
)

func TestMain(m *testing.M) {
	git.RunGitTests(m)
}
