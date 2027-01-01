package agent

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/api/chatcompletions"
	"charm.land/fantasy/v2/transport"
	"github.com/stretchr/testify/require"
)

// TestProviderClientKeepsStatusOnAnUndecodableBody guards the dependency every
// status-keyed recovery path (OAuth renewal on a 401 included) relies on.
//
// A body that is not the documented error envelope must still surface the
// HTTP status and raw body on the *fantasy.Error, which is the difference
// between "rate limited, wait" and a line about JSON that nobody can act on.
//
// If a dependency change ever loses the status or body, this fails here
// rather than in front of a user.
func TestProviderClientKeepsStatusOnAnUndecodableBody(t *testing.T) {
	t.Parallel()

	for _, body := range []string{
		`{"error":"Unauthorized"}`, // error field is a string, not an object
		`"Overloaded"`,             // the whole body is a bare string
		`502 Bad Gateway`,          // not JSON at all, as a CDN would answer
	} {
		t.Run(body, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("content-type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, body)
			}))
			defer srv.Close()

			client := &chatcompletions.Client{Transport: transport.Client{
				BaseURL: srv.URL,
				Auth:    transport.Bearer("test"),
			}}
			_, err := fantasy.Generate(t.Context(), client, &fantasy.Request{
				Model:    "gpt-4",
				Messages: []fantasy.Message{fantasy.User("hi")},
			})

			var apiErr *fantasy.Error
			require.ErrorAs(t, err, &apiErr, "got %T: %v", err, err)
			require.Equal(t, http.StatusTooManyRequests, apiErr.Status)
			require.Contains(t, string(apiErr.Body), body,
				"the body has to survive, or there is nothing left to report")
		})
	}
}

// TestUnauthorizedStillOnlyMatchesA401 keeps the 401 check from widening:
// an error with no status must not be treated as a refused credential.
func TestUnauthorizedStillOnlyMatchesA401(t *testing.T) {
	t.Parallel()

	require.True(t, isUnauthorized(&fantasy.Error{Status: 401}))
	require.False(t, isUnauthorized(&fantasy.Error{Status: 500}))
	require.False(t, isUnauthorized(&fantasy.Error{Message: "Unauthorized"}),
		"an error with no status is not a 401")
	require.False(t, isUnauthorized(fmt.Errorf("wrapped: %w", &fantasy.Error{Status: 400})))
}
