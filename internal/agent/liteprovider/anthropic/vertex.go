//go:build liteprovider && !nogoogle

package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"charm.land/fantasy"
	"golang.org/x/oauth2"
	goauth "golang.org/x/oauth2/google"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/transport"
)

// vertexVersion is the anthropic_version value Vertex AI expects in the body.
const vertexVersion = "vertex-2023-10-16"

// vertexScope is the OAuth2 scope used for Vertex AI.
const vertexScope = "https://www.googleapis.com/auth/cloud-platform"

func (a languageModel) sendVertex(ctx context.Context, call fantasy.Call, params *messagesRequest, stream bool) (*http.Response, error) {
	tok, err := vertexToken(ctx, a.options.skipAuth)
	if err != nil {
		return nil, err
	}

	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("marshal vertex request: %w", err)
	}
	var body map[string]any
	if err := json.Unmarshal(encoded, &body); err != nil {
		return nil, fmt.Errorf("marshal vertex request: %w", err)
	}
	model, _ := body["model"].(string)
	delete(body, "model")
	if _, ok := body["anthropic_version"]; !ok {
		body["anthropic_version"] = vertexVersion
	}

	specifier := "rawPredict"
	if stream {
		specifier = "streamRawPredict"
	}

	base := a.baseURL
	if base == "" {
		base = vertexBaseURL(a.options.vertexLocation)
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("parse vertex base URL: %w", err)
	}
	u = u.JoinPath(fmt.Sprintf(
		"v1/projects/%s/locations/%s/publishers/anthropic/models/%s:%s",
		a.options.vertexProject,
		a.options.vertexLocation,
		model,
		specifier,
	))

	headers := callHeaders(call)
	headers.Set("Authorization", "Bearer "+tok.AccessToken)

	resp, err := a.client.Do(ctx, &transport.Request{
		Method:    http.MethodPost,
		URL:       u.String(),
		Headers:   headers,
		Body:      body,
		ExtraBody: callExtraBody(call),
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, transport.ErrorFromResponse(resp)
	}
	return resp, nil
}

func vertexToken(ctx context.Context, skipAuth bool) (*oauth2.Token, error) {
	var ts oauth2.TokenSource
	if skipAuth {
		ts = oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "dummy-token"})
	} else {
		creds, err := goauth.FindDefaultCredentials(ctx, vertexScope)
		if err != nil {
			return nil, err
		}
		ts = creds.TokenSource
	}
	return ts.Token()
}

func vertexBaseURL(location string) string {
	switch location {
	case "global":
		return "https://aiplatform.googleapis.com/"
	case "us":
		return "https://aiplatform.us.rep.googleapis.com/"
	case "eu":
		return "https://aiplatform.eu.rep.googleapis.com/"
	default:
		return fmt.Sprintf("https://%s-aiplatform.googleapis.com/", location)
	}
}
