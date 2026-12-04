// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package utils

import (
	"testing"

	"hanzo.ai/git/models/unittest"
	"hanzo.ai/git/modules/setting"
	webhook_service "hanzo.ai/git/services/webhook"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m, &unittest.TestOptions{
		SetUp: func() error {
			setting.LoadQueueSettings()
			return webhook_service.Init()
		},
	})
}
