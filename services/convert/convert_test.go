// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"testing"
	"time"

	actions_model "github.com/hanzoai/git/models/actions"
	"github.com/hanzoai/git/modules/timeutil"

	"github.com/stretchr/testify/assert"
)

func TestToActionRunnerLastHeard(t *testing.T) {
	t.Run("never heard from", func(t *testing.T) {
		r := ToActionRunner(t.Context(), &actions_model.ActionRunner{ID: 1, Name: "silent"})
		assert.True(t, r.LastOnline.IsZero())
		assert.True(t, r.LastActive.IsZero())
		assert.Equal(t, "offline", r.Status)
	})

	t.Run("online and active", func(t *testing.T) {
		online := time.Now().Add(-5 * time.Second).Truncate(time.Second)
		active := time.Now().Add(-2 * time.Second).Truncate(time.Second)
		r := ToActionRunner(t.Context(), &actions_model.ActionRunner{
			ID:         2,
			Name:       "busy",
			LastOnline: timeutil.TimeStamp(online.Unix()),
			LastActive: timeutil.TimeStamp(active.Unix()),
		})
		assert.True(t, online.Equal(r.LastOnline))
		assert.True(t, active.Equal(r.LastActive))
		assert.Equal(t, "online", r.Status)
		assert.True(t, r.Busy)
	})
}
