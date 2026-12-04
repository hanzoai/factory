// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package activitypub

import (
	"net/http"

	"hanzo.ai/git/services/context"
)

func NotImplemented(ctx *context.APIContext) {
	http.Error(ctx.Resp, "Not implemented", http.StatusNotImplemented)
}
