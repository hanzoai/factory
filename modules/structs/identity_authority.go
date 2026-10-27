// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT
package structs

// IdentityAuthority is the instance's configured native identity authority.
type IdentityAuthority struct {
	Authority      string `json:"authority"`
	Issuer         string `json:"issuer"`
	ReaderAPI      bool   `json:"readerAPI"`
	CredentialRole string `json:"credentialRole,omitempty"`
	MachineAPI     bool   `json:"machineAPI"`
}
