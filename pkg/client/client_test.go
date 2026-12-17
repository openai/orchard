package client_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cirruslabs/orchard/pkg/client"
	"github.com/stretchr/testify/require"
)

func TestWebSocketHandshakeErrors(t *testing.T) {
	for _, status := range []int{
		http.StatusNotFound,
		http.StatusExpectationFailed,
		http.StatusSwitchingProtocols,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(status)
				}),
			)
			t.Cleanup(server.Close)

			controller, err := client.New(client.WithAddress(server.URL))
			require.NoError(t, err)

			_, err = controller.VMs().ExecSession(t.Context(), "vm", client.ExecSessionOptions{
				Command: "true",
			})
			require.ErrorContains(t, err, "failed to WebSocket dial")

			if status == http.StatusSwitchingProtocols {
				require.NotErrorIs(t, err, client.ErrAPI)

				return
			}

			var apiError *client.APIError
			require.ErrorAs(t, err, &apiError)
			require.Equal(t, status, apiError.StatusCode)
			require.ErrorIs(t, err, client.ErrAPI)

			if status == http.StatusNotFound {
				require.ErrorContains(t, err, "are you sure this VM exists on the controller?")
			}
		})
	}
}

func TestWebSocketCancellation(t *testing.T) {
	controller, err := client.New(client.WithAddress("http://localhost"))
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = controller.VMs().ExecSession(ctx, "vm", client.ExecSessionOptions{
		Command: "true",
	})
	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, client.ErrAPI)
}

func TestHTTPRequestContextErrors(t *testing.T) {
	controller, err := client.New(client.WithAddress("http://localhost"))
	require.NoError(t, err)

	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		_, err := controller.VMs().List(ctx)
		require.ErrorIs(t, err, client.ErrFailed)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("deadline exceeded", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
		defer cancel()

		_, err := controller.VMs().List(ctx)
		require.ErrorIs(t, err, client.ErrFailed)
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}
