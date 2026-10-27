// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT
package misc

import (
	"github.com/hanzoai/git/modules/setting"
	api "github.com/hanzoai/git/modules/structs"
	"github.com/hanzoai/git/services/context"
	"net/http"
)

// IdentityAuthority describes the identity authority without disclosing accounts.
func IdentityAuthority(ctx *context.APIContext) {
	// swagger:operation GET /identity-authority miscellaneous getIdentityAuthority
	// ---
	// summary: Discover the native identity authority and machine API readiness
	// responses:
	//   "200":
	//     description: Native identity authority
	//     schema:
	//       "$ref": "#/definitions/IdentityAuthority"
	ctx.Resp.Header().Set("Cache-Control", "no-store")
	role, _ := ctx.Data["IAMCredentialRole"].(string)
	ctx.JSON(http.StatusOK, api.IdentityAuthority{Authority: "hanzo-iam", Issuer: setting.IAM.Issuer, MachineAPI: setting.IAM.MachineSubject != "" && setting.IAM.MachineSubject != setting.IAM.ReaderSubject, ReaderAPI: setting.IAM.ReaderSubject != "" && setting.IAM.MachineSubject != setting.IAM.ReaderSubject, CredentialRole: role})
}
