// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package oauth2_provider

import (
	"context"

	"github.com/hanzoai/git/modules/setting"
)

// Init initializes the oauth source
func Init(ctx context.Context) error {
	if !setting.OAuth2.Enabled {
		return nil
	}

	return InitSigningKey()
}
