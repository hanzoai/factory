// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package indexer

import (
	code_indexer "hanzo.ai/git/modules/indexer/code"
	issue_indexer "hanzo.ai/git/modules/indexer/issues"
	stats_indexer "hanzo.ai/git/modules/indexer/stats"
	notify_service "hanzo.ai/git/services/notify"
)

// Init initialize the repo indexer
func Init() error {
	notify_service.RegisterNotifier(NewNotifier())

	issue_indexer.InitIssueIndexer(false)
	code_indexer.Init()
	return stats_indexer.Init()
}
