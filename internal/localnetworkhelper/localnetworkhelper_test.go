//go:build unix

package localnetworkhelper //nolint:testpackage // Stream and cancellation tests need private socket and request state.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/puzpuzpuz/xsync/v4"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const helperTestTimeout = 5 * time.Second

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == CommandName {
		if err := Serve(3); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}

		os.Exit(0)
	}

	os.Exit(m.Run())
}

func TestPrivilegedDialAcrossSocketReads(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), helperTestTimeout)
	t.Cleanup(cancel)

	helper, err := New(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, helper.Close()) })

	// The request spans the old 4 KiB read boundary. An unknown network keeps the error reply short.
	_, err = helper.PrivilegedDialContext(ctx, "unknown", strings.Repeat("x", 8*1024))
	require.ErrorContains(t, err, "unknown network unknown")

	// The invalid host is included in the error, forcing the response across the read boundary too.
	_, err = helper.PrivilegedDialContext(ctx, "tcp", strings.Repeat("a", 6000)+":1")
	require.ErrorContains(t, err, "no such host")

	transport := &http.Transport{DialContext: helper.PrivilegedDialContext}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{
		Transport: transport,
		Timeout:   helperTestTimeout,
	}

	for _, body := range []string{"first", "second"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(server.Close)

		t.Run(body, func(t *testing.T) {
			t.Parallel()

			request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
			require.NoError(t, err)

			response, err := client.Do(request)
			require.NoError(t, err)
			defer response.Body.Close()

			data, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.Equal(t, body, string(data))
		})
	}
}

func TestPrivilegedDialCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), helperTestTimeout)
	defer cancel()

	helper := &LocalNetworkHelper{requestsUnprocessed: make(chan dialRequest)}
	done := make(chan error, 1)

	go func() {
		_, err := helper.PrivilegedDialContext(ctx, "tcp", "127.0.0.1:1")
		done <- err
	}()

	// Cancel after the request has been handed off, while the caller is waiting for its reply.
	select {
	case <-helper.requestsUnprocessed:
		cancel()
	case <-ctx.Done():
		t.Fatal("dial request was not dispatched")
	}

	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(helperTestTimeout):
		t.Fatal("dial did not return after cancellation")
	}
}

func TestSplitHelperResponseWithDescriptor(t *testing.T) {
	helper, sender := newResponseTestHelper(t)
	socket, rights := newTestUDPSocket(t)
	replyCh := make(chan dialReply, 1)

	// A long token forces multiple reads even when the response is sent in one write.
	token := strings.Repeat("t", responseBufferSize)
	helper.requestsProcessed.Store(token, dialRequest{replyCh: replyCh})

	response, err := json.Marshal(socketResponse{Token: token})
	require.NoError(t, err)

	n, _, err := sender.WriteMsgUnix(response, rights, nil)
	require.NoError(t, err)
	require.Equal(t, len(response), n)
	require.NoError(t, sender.CloseWrite())

	helper.handleResponses()

	require.Len(t, replyCh, 1)
	reply := <-replyCh
	require.NoError(t, reply.err)
	require.NotNil(t, reply.conn)
	t.Cleanup(func() { require.NoError(t, reply.conn.Close()) })
	require.Equal(t, socket.LocalAddr(), reply.conn.LocalAddr())
}

func TestDescriptorAfterSplitResponseRemainsWithItsResponse(t *testing.T) {
	helper, sender := newResponseTestHelper(t)
	socket, rights := newTestUDPSocket(t)
	firstReply := make(chan dialReply, 1)
	secondReply := make(chan dialReply, 1)
	helper.requestsProcessed.Store("first", dialRequest{replyCh: firstReply})
	helper.requestsProcessed.Store("second", dialRequest{replyCh: secondReply})

	firstError := strings.Repeat("x", responseBufferSize+100)
	firstResponse, err := json.Marshal(socketResponse{
		Token: "first",
		Error: firstError,
	})
	require.NoError(t, err)

	_, err = sender.Write(firstResponse)
	require.NoError(t, err)

	secondResponse, err := json.Marshal(socketResponse{Token: "second"})
	require.NoError(t, err)

	n, _, err := sender.WriteMsgUnix(secondResponse, rights, nil)
	require.NoError(t, err)
	require.Equal(t, len(secondResponse), n)
	require.NoError(t, sender.CloseWrite())

	// Queue both responses before reading so Linux can coalesce the error's tail with the descriptor.
	helper.handleResponses()

	require.Len(t, firstReply, 1)
	require.EqualError(t, (<-firstReply).err, firstError)

	require.Len(t, secondReply, 1)
	reply := <-secondReply
	require.NoError(t, reply.err)
	require.NotNil(t, reply.conn)
	t.Cleanup(func() { require.NoError(t, reply.conn.Close()) })
	require.Equal(t, socket.LocalAddr(), reply.conn.LocalAddr())
}

func newResponseTestHelper(t *testing.T) (*LocalNetworkHelper, *net.UnixConn) {
	t.Helper()

	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	require.NoError(t, err)

	files := []*os.File{
		os.NewFile(uintptr(fds[0]), "receiver"),
		os.NewFile(uintptr(fds[1]), "sender"),
	}
	for _, file := range files {
		t.Cleanup(func() { require.NoError(t, file.Close()) })
	}

	var conns [2]*net.UnixConn
	for i, file := range files {
		conn, err := net.FileConn(file)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, conn.Close()) })

		unixConn, ok := conn.(*net.UnixConn)
		require.True(t, ok)
		require.NoError(t, unixConn.SetDeadline(time.Now().Add(helperTestTimeout)))
		conns[i] = unixConn
	}

	return &LocalNetworkHelper{
		unixConn:          conns[0],
		requestsProcessed: xsync.NewMap[string, dialRequest](),
	}, conns[1]
}

func newTestUDPSocket(t *testing.T) (*net.UDPConn, []byte) {
	t.Helper()

	socket, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, socket.Close()) })

	raw, err := socket.SyscallConn()
	require.NoError(t, err)

	var rights []byte
	require.NoError(t, raw.Control(func(fd uintptr) { rights = unix.UnixRights(int(fd)) }))

	return socket, rights
}
