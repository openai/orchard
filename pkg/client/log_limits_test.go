package client_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/cirruslabs/orchard/pkg/client"
	"github.com/stretchr/testify/require"
)

func TestNegativeEventLimitsFailBeforeRequest(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, "[]")
	}))
	defer server.Close()

	api, err := client.New(client.WithAddress(server.URL))
	require.NoError(t, err)

	t.Run("logs", func(t *testing.T) {
		_, err := api.VMs().LogsWithOptions(t.Context(), "build", client.LogsOptions{Limit: -1})
		require.ErrorContains(t, err, "limit")
	})
	t.Run("events page", func(t *testing.T) {
		_, _, err := api.VMs().EventsPage(t.Context(), "build", client.EventsPageOptions{Limit: -1})
		require.ErrorContains(t, err, "limit")
	})
	require.Zero(t, calls.Load())
}

func TestNonNegativeEventLimitsPreserveRequests(t *testing.T) {
	requests := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.URL.Query().Get("limit")
		_, _ = io.WriteString(w, "[]")
	}))
	defer server.Close()
	api, err := client.New(client.WithAddress(server.URL))
	require.NoError(t, err)

	_, err = api.VMs().LogsWithOptions(t.Context(), "build", client.LogsOptions{})
	require.NoError(t, err)
	_, err = api.VMs().LogsWithOptions(t.Context(), "build", client.LogsOptions{Limit: 5})
	require.NoError(t, err)
	_, _, err = api.VMs().EventsPage(t.Context(), "build", client.EventsPageOptions{})
	require.NoError(t, err)
	_, _, err = api.VMs().EventsPage(t.Context(), "build", client.EventsPageOptions{Limit: 5})
	require.NoError(t, err)

	for _, want := range []string{"", "5", "", "5"} {
		select {
		case got := <-requests:
			require.Equal(t, want, got)
		default:
			t.Fatal("expected request")
		}
	}
}
