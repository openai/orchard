package client

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

func TestHTTPClientForWebSocketHonorsWait(t *testing.T) {
	devClient, err := New(WithAddress("http://localhost"))
	require.NoError(t, err)

	httpClient := devClient.httpClientForWebSocket(map[string]string{waitParameterName: "120"})

	require.Equal(t, 150*time.Second, httpClient.Timeout)
	require.Same(t, devClient.httpClient.Transport, httpClient.Transport)
}

func TestExecSessionBuildsReconnectableQuery(t *testing.T) {
	var query map[string][]string

	server := httptest.NewServer(
		http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			query = request.URL.Query()

			conn, err := websocket.Accept(writer, request, nil)
			if err != nil {
				t.Errorf("failed to accept WebSocket connection: %v", err)

				return
			}

			defer conn.CloseNow()
		}),
	)
	defer server.Close()

	devClient, err := New(WithAddress(server.URL))
	require.NoError(t, err)

	conn, err := devClient.VMs().ExecSession(t.Context(), "vm", ExecSessionOptions{
		Command:     "echo hello",
		Interactive: true,
		TTY:         true,
		Rows:        24,
		Cols:        80,
		Env:         map[string]string{"GREETING": "hello"},
		Workdir:     "/tmp",
		WaitSeconds: 7,
		Session:     "resume-me",
	})
	require.NoError(t, err)
	defer conn.CloseNow()

	require.Equal(t, []string{"echo hello"}, query["command"])
	require.Equal(t, []string{"true"}, query["interactive"])
	require.Equal(t, []string{"true"}, query["tty"])
	require.Equal(t, []string{"24"}, query["rows"])
	require.Equal(t, []string{"80"}, query["cols"])
	require.Equal(t, []string{"hello"}, query["env[GREETING]"])
	require.Equal(t, []string{"/tmp"}, query["workdir"])
	require.Equal(t, []string{"7"}, query[waitParameterName])
	require.Equal(t, []string{"resume-me"}, query["session"])
}

func TestUIDBoundOperationsFailClosedOnLegacyController(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()
	devClient, err := New(WithAddress(server.URL))
	require.NoError(t, err)
	require.Error(t, devClient.VMs().DeleteWithUID(t.Context(), "vm", ""))
	require.Empty(t, paths)
	require.Error(t, devClient.VMs().DeleteWithUID(t.Context(), "vm", "12345678-1234-4234-8234-123456789abc"))
	conn, err := devClient.VMs().ExecSession(t.Context(), "vm", ExecSessionOptions{
		Command: "id", ExpectedUID: "12345678-1234-4234-8234-123456789abc", Session: "shared",
	})
	require.Error(t, err)
	require.Nil(t, conn)
	require.Equal(t, []string{
		"/v1/vms/vm/uid/12345678-1234-4234-8234-123456789abc",
		"/v1/vms/vm/uid/12345678-1234-4234-8234-123456789abc/exec",
	}, paths)
}

func TestUIDBoundOperationsRejectMalformedUIDWithoutRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid UID must never reach the server")
		http.NotFound(w, r)
	}))
	defer server.Close()
	devClient, err := New(WithAddress(server.URL))
	require.NoError(t, err)
	for _, uid := range []string{".", "..", "../..", "a/b", "%2e%2e", " ", "not-a-uuid"} {
		require.Error(t, devClient.VMs().DeleteWithUID(t.Context(), "vm", uid))
		conn, err := devClient.VMs().ExecSession(t.Context(), "vm", ExecSessionOptions{Command: "id", ExpectedUID: uid})
		require.Error(t, err)
		require.Nil(t, conn)
	}
}
