// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package repo_test

import (
	"testing"

	"hanzo.ai/git/models/unittest"

	_ "hanzo.ai/git/models" // register table model
	_ "hanzo.ai/git/models/actions"
	_ "hanzo.ai/git/models/activities"
	_ "hanzo.ai/git/models/perm/access" // register table model
	_ "hanzo.ai/git/models/repo"        // register table model
	_ "hanzo.ai/git/models/user"        // register table model
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}
