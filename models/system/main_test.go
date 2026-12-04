// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package system_test

import (
	"testing"

	"hanzo.ai/git/models/unittest"

	_ "hanzo.ai/git/models" // register models
	_ "hanzo.ai/git/models/actions"
	_ "hanzo.ai/git/models/activities"
	_ "hanzo.ai/git/models/system" // register models of system
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}
