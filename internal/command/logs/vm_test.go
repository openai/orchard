package logs_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/cirruslabs/orchard/internal/command/logs"
	"github.com/stretchr/testify/require"
)

func TestNegativeTailDoesNotFetchLogs(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, "[]")
	}))
	defer server.Close()

	t.Setenv("ORCHARD_HOME", t.TempDir())
	t.Setenv("ORCHARD_URL", server.URL)
	cmd := logs.NewCommand()
	cmd.SetArgs([]string{"vm", "build", "--tail=-1"})
	require.ErrorContains(t, cmd.Execute(), "--tail")
	require.Zero(t, calls.Load())
}

func TestNonNegativeTailPreservesRequests(t *testing.T) {
	requests := make(chan string, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.URL.RawQuery
		_, _ = io.WriteString(w, "[]")
	}))
	defer server.Close()

	t.Setenv("ORCHARD_HOME", t.TempDir())
	t.Setenv("ORCHARD_URL", server.URL)

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"vm", "build"}, ""},
		{[]string{"vm", "build", "--tail=0"}, ""},
		{[]string{"vm", "build", "--tail=5"}, "limit=5&order=desc"},
	} {
		cmd := logs.NewCommand()
		cmd.SetArgs(tc.args)
		require.NoError(t, cmd.Execute())
		select {
		case got := <-requests:
			require.Equal(t, tc.want, got)
		default:
			t.Fatal("expected request")
		}
	}
}
