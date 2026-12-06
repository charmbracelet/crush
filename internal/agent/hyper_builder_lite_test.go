//go:build liteprovider

package agent

import (
	"net/http"
	"os"
	"testing"

	"charm.land/fantasy"
	"charm.land/x/vcr"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/openaicompat"
)

func hyperBuilder(model string) builderFunc {
	return func(t *testing.T, r *vcr.Recorder) (fantasy.LanguageModel, error) {
		provider, err := openaicompat.New(
			openaicompat.WithBaseURL("https://hyper.charm.land/v1"),
			openaicompat.WithAPIKey(os.Getenv("CRUSH_HYPER_API_KEY")),
			openaicompat.WithHTTPClient(&http.Client{Transport: r}),
		)
		if err != nil {
			return nil, err
		}
		return provider.LanguageModel(t.Context(), model)
	}
}
