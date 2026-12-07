//go:build liteprovider && nogoogle

package anthropic

import (
	"context"
	"errors"
	"net/http"

	"charm.land/fantasy"
)

// sendVertex is unreachable when Google support is excluded at build time.
func (languageModel) sendVertex(context.Context, fantasy.Call, *messagesRequest, bool) (*http.Response, error) {
	return nil, errors.New("vertex provider disabled at build time (rebuild without -tags nogoogle)")
}
