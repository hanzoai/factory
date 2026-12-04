// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package auth_test

import (
	"testing"

	"hanzo.ai/git/models/unittest"

	_ "hanzo.ai/git/models"
	_ "hanzo.ai/git/models/actions"
	_ "hanzo.ai/git/models/activities"
	_ "hanzo.ai/git/models/auth"
	_ "hanzo.ai/git/models/perm/access"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}
