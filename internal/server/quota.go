package server

import (
	"errors"
	"net/http"

	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/proto"
)

// handleGetWorkspaceProviderUsage returns a provider's quota, read with the server's credential.
func (c *controllerV1) handleGetWorkspaceProviderUsage(w http.ResponseWriter, r *http.Request) {
	id, provider := r.PathValue("id"), r.PathValue("provider")
	if !checkProviderID(w, provider) {
		return
	}
	meters, err := c.backend.ProviderUsage(r.Context(), id, provider)
	if err != nil {
		c.handleQuotaError(w, r, err)
		return
	}
	jsonEncode(w, proto.ProviderUsageResponse{Meters: meters})
}

// handleGetWorkspaceHyperCredits returns the hypercredit balance, read with the server's credential.
func (c *controllerV1) handleGetWorkspaceHyperCredits(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	credits, ok, err := c.backend.HyperCredits(r.Context(), id)
	if err != nil {
		c.handleQuotaError(w, r, err)
		return
	}
	jsonEncode(w, proto.HyperCreditsResponse{Credits: credits, Available: ok})
}

// handleQuotaError answers a failed quota read without logging, since clients poll and upstreams are flaky.
func (c *controllerV1) handleQuotaError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, backend.ErrWorkspaceNotFound):
		c.handleError(w, r, err)
	case errors.Is(err, config.ErrNoUsageEndpoint):
		jsonError(w, http.StatusNotFound, err.Error())
	default:
		jsonError(w, http.StatusBadGateway, err.Error())
	}
}
