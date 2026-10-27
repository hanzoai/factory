// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT
package misc

import (
	"github.com/hanzoai/git/services/context"
	repo_service "github.com/hanzoai/git/services/repository"
	"net/http"
)

// PublicActivity returns historical public Git activity.
func PublicActivity(ctx *context.APIContext) {
	// swagger:operation GET /activity miscellaneous getPublicActivity
	// ---
	// summary: Count reachable commits across public non-fork repositories
	// parameters:
	// - name: scope
	//   in: query
	//   type: string
	//   enum: [hanzo, ecosystem]
	// responses:
	//   "200":
	//     description: Historical public activity
	//     schema:
	//       "$ref": "#/definitions/PublicActivity"
	//   "503":
	//     description: The initial historical scan is warming
	scope := ctx.FormString("scope")
	if scope == "" {
		scope = "hanzo"
	}
	if scope != "hanzo" && scope != "ecosystem" {
		ctx.APIError(http.StatusBadRequest, "scope must be hanzo or ecosystem")
		return
	}
	ctx.Resp.Header().Set("Access-Control-Allow-Origin", "*")
	ctx.Resp.Header().Set("Cache-Control", "public, max-age=30")
	value := repo_service.PublicHistory(scope)
	if value == nil {
		ctx.Resp.Header().Set("Retry-After", "5")
		ctx.JSON(http.StatusServiceUnavailable, map[string]string{"error": "public history is warming"})
		return
	}
	ctx.JSON(http.StatusOK, value)
}
