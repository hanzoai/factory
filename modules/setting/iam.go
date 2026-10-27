// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"strings"

	"github.com/hanzoai/git/modules/log"
)

// IAM is the identity provider this instance signs people in with and verifies
// credentials against.
//
// It answers two questions that are not the same, so a deployment can answer the
// first without the second:
//
//   - "can I verify a bearer this issuer signed" — needs the issuer's public keys
//     and nothing else, so ISSUER alone turns it on;
//   - "can a browser sign in here" — the authorization-code exchange authenticates
//     this instance as a client, so it also needs CLIENT_ID and CLIENT_SECRET.
//
// Coupling them once cost the second's prerequisites to the first: with no client
// configured, a git push, a CI clone and a package pull — every one of which
// presents a bearer and needs no client credential at all — could not be verified.
var IAM = struct {
	// Issuer is the OIDC issuer, e.g. https://hanzo.id. Discovery is derived from
	// it, so a deployment states one URL rather than several that can disagree.
	Issuer string `ini:"ISSUER"`
	// MachineSubject is the immutable IAM subject allowed to administer the API.
	// Its linked Forge account must also be an active administrator. Empty grants none.
	MachineSubject string `ini:"MACHINE_SUBJECT"`
	// ReaderSubject is the distinct IAM subject used by build contexts and package reads.
	ReaderSubject string `ini:"READER_SUBJECT"`
	// ClientID is this instance's own IAM application, e.g. hanzo-git. Applications
	// are named <org>-<app>, so it also names the organization people sign in to.
	ClientID string `ini:"CLIENT_ID"`
	// ClientSecret authenticates this instance at the token endpoint. Read from
	// CLIENT_SECRET_URI (file:) or CLIENT_SECRET.
	ClientSecret string `ini:"-"`
	// SignUp is where the sign-in page sends a person with no account: the brand's
	// own sign-up, since accounts are IAM's to make.
	SignUp string `ini:"SIGNUP"`
}{
	SignUp: "https://hanzo.ai/signup",
}

// IAMOrganization is the organization this instance's application belongs to: the
// first word of its client id.
func IAMOrganization() string {
	org, _, _ := strings.Cut(IAM.ClientID, "-")
	return org
}

func loadIAMFrom(rootCfg ConfigProvider) {
	sec := rootCfg.Section("iam")
	if err := sec.MapTo(&IAM); err != nil {
		log.Fatal("Failed to map IAM settings: %v", err)
	}
	IAM.Issuer = strings.TrimRight(strings.TrimSpace(IAM.Issuer), "/")
	IAM.ClientSecret = loadSecret(sec, "CLIENT_SECRET_URI", "CLIENT_SECRET")
}
