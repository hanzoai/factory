// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

//go:build windows

package auth

import (
	"github.com/quasoft/websspi"
)

type SSPIUserInfo = websspi.UserInfo

func sspiAuthInit() error {
	var err error
	config := websspi.NewConfig()
	sspiAuth, err = websspi.New(config)
	return err
}
