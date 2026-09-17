// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package avatar_test

import (
	"testing"

	"github.com/hanzoai/git/modules/avatar"

	"github.com/stretchr/testify/assert"
)

// The data is fixed bytes rather than an encoded image. HashAvatar promises that
// one identity with the same data always hashes the same and that two identities
// with the same data do not collide — a property of the function. Hashing what
// image/png had just written measured the encoder instead, so all four values
// changed the moment the standard library wrote a 32x32 RGBA in 101 bytes where
// it used to take 104.
func Test_HashAvatar(t *testing.T) {
	data := []byte("avatar bytes that do not come from a library")

	assert.Equal(t, "01611bb7885492ca6ff532f597faf1c10965429128a466c5863a2cc85e5c12a9", avatar.HashAvatar(1, data))
	assert.Equal(t, "c683114372c3a74e831c1a15ed2efdcf41d2df6bb4deef80d45d9ceb280e9117", avatar.HashAvatar(8, data))
	assert.Equal(t, "af5e9f4c5fe3374d4d42020e0afc098d94f2d797eb50dee963ba89c4616ec27d", avatar.HashAvatar(1024, data))
	assert.Equal(t, "161178642c7d59eb25a61dddced5e6b66eae1c70880d5f148b1b497b767e72d9", avatar.HashAvatar(1024, []byte{}))
}
