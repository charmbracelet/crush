package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/usage"
)

// ProviderUsage asks the server, which holds the credential, for a provider's quota; a server predating the route yields [ErrUnsupported].
func (c *Client) ProviderUsage(ctx context.Context, id, providerID string) ([]usage.Meter, error) {
	// Built escaped by hand: sendReq would double-escape, and a slash in the ID must stay inside its path segment.
	path := fmt.Sprintf("/v1/workspaces/%s/providers/%s/usage", url.PathEscape(id), url.PathEscape(providerID))
	req, err := c.buildReq(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get provider usage: %w", err)
	}
	rsp, err := c.h.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to get provider usage: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkQuotaStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get provider usage: %w", err)
	}
	var result proto.ProviderUsageResponse
	if err := json.NewDecoder(rsp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode provider usage: %w", err)
	}
	return result.Meters, nil
}

// HyperCredits asks the server for the hypercredit balance; ok is false when it has no Hyper credential, and a server predating the route yields [ErrUnsupported].
func (c *Client) HyperCredits(ctx context.Context, id string) (credits *int, ok bool, err error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/hyper/credits", id), nil, nil)
	if err != nil {
		return nil, false, fmt.Errorf("failed to get hyper credits: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkQuotaStatus(rsp); err != nil {
		return nil, false, fmt.Errorf("failed to get hyper credits: %w", err)
	}
	var result proto.HyperCreditsResponse
	if err := json.NewDecoder(rsp.Body).Decode(&result); err != nil {
		return nil, false, fmt.Errorf("failed to decode hyper credits: %w", err)
	}
	return result.Credits, result.Available, nil
}

// checkQuotaStatus is checkStatus, except a 404 from the router rather than a handler, which answers in JSON, means the server predates the route.
func checkQuotaStatus(rsp *http.Response) error {
	err := checkStatus(rsp)
	if rsp.StatusCode == http.StatusNotFound && !strings.HasPrefix(rsp.Header.Get("Content-Type"), "application/json") {
		return fmt.Errorf("%w: %w", ErrUnsupported, err)
	}
	return err
}
