// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"testing"

	repo_model "hanzo.ai/git/models/repo"
	"hanzo.ai/git/modules/setting"
	"github.com/stretchr/testify/assert"
)

func TestIsProgressiveAgentDocPath(t *testing.T) {
	assert.True(t, IsProgressiveAgentDocPath("CLAUDE.md"))
	assert.True(t, IsProgressiveAgentDocPath("/CLAUDE.md"))
	assert.True(t, IsProgressiveAgentDocPath("AGENTS.md"))
	assert.False(t, IsProgressiveAgentDocPath("subdir/CLAUDE.md"))
	assert.False(t, IsProgressiveAgentDocPath("README.md"))
	assert.False(t, IsProgressiveAgentDocPath(""))
}

func TestRenderProgressiveClaudeMD(t *testing.T) {
	r := &repo_model.Repository{
		OwnerName:   "hanzoai",
		Name:        "cloud",
		Description: "Unified Hanzo Cloud binary",
	}
	out := RenderProgressiveClaudeMD(r, "CLAUDE.md")
	assert.Contains(t, out, "# hanzoai/cloud")
	assert.Contains(t, out, "Unified Hanzo Cloud binary")
	assert.Contains(t, out, "https://hanzoskills.com/CLAUDE.md")
	assert.Contains(t, out, "https://hanzoskills.com/llms.txt")
	assert.Contains(t, out, "https://hanzoskills.com/oss/hanzoai.md")
	assert.Contains(t, out, "https://hanzoskills.com/oss/index.md")
	assert.Contains(t, out, "https://docs.hanzo.ai/docs/skills")
	assert.Less(t, len(out), 2500)

	agentsOut := RenderProgressiveClaudeMD(r, "AGENTS.md")
	assert.Contains(t, agentsOut, "`AGENTS.md`")
	assert.Contains(t, agentsOut, "curl -fsSL https://hanzoskills.com/AGENTS.md >> AGENTS.md")

	origAppURL := setting.AppURL
	setting.AppURL = ""
	t.Cleanup(func() { setting.AppURL = origAppURL })

	rootOut := RenderProgressiveClaudeMD(nil, "CLAUDE.md")
	assert.Contains(t, rootOut, "# Hanzo Factory")
	assert.Contains(t, rootOut, "> Factory: https://factory.hanzo.ai")
	assert.NotContains(t, rootOut, "forge.hanzo.ai")
}
