// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package db_test

import (
	"testing"

	"hanzo.ai/git/models/unittest"

	_ "hanzo.ai/git/models"
	_ "hanzo.ai/git/models/repo"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}
