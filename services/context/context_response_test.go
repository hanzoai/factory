// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package context_test

import (
	gocontext "context"
	"io"
	"net/http"
	"testing"

	"github.com/hanzoai/git/modules/templates"
	"github.com/hanzoai/git/services/contexttest"

	"github.com/stretchr/testify/assert"
)

type recordingRender struct{ rendered []templates.TplName }

func (r *recordingRender) TemplateLookup(string, gocontext.Context) (templates.TemplateExecutor, error) {
	return nil, nil //nolint:nilnil // the test never looks a template up
}

func (r *recordingRender) HTML(w io.Writer, status int, name templates.TplName, _ any, _ gocontext.Context) error {
	r.rendered = append(r.rendered, name)
	w.(http.ResponseWriter).WriteHeader(status)
	return nil
}

// A signed-out visitor who follows a broken link in a browser gets the styled 404 page. Only a client that does not ask
// for HTML (an API call, a script, a link checker) gets the one-line plain answer.
func TestNotFoundAnswersByWhatTheClientAccepts(t *testing.T) {
	for _, tc := range []struct {
		name, accept string
		wantPage     bool
	}{
		{"browser navigation", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", true},
		{"html only", "text/html", true},
		{"script", "*/*", false},
		{"json", "application/json", false},
		{"no header", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			render := &recordingRender{}
			ctx, resp := contexttest.MockContext(t, "/no/such/page", contexttest.MockContextOption{Render: render})
			if tc.accept != "" {
				ctx.Req.Header.Set("Accept", tc.accept)
			}

			ctx.NotFound(nil)

			assert.Equal(t, http.StatusNotFound, resp.Code)
			if tc.wantPage {
				assert.Equal(t, []templates.TplName{"status/404"}, render.rendered)
				return
			}
			assert.Empty(t, render.rendered)
			assert.Equal(t, "Not found.\n", resp.Body.String())
		})
	}
}
