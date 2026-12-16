//go:build unix

package localnetworkhelper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/puzpuzpuz/xsync/v4"
	"golang.org/x/sys/unix"
)

const (
	CommandName        = "localnetworkhelper"
	responseBufferSize = 4096
)

type socketRequest struct {
	Token   string `json:"token"`
	Network string `json:"network"`
	Addr    string `json:"addr"`
}

type socketResponse struct {
	Token string `json:"token"`
	Error string `json:"error"`
}

type dialRequest struct {
	network string
	addr    string
	replyCh chan dialReply
}

type dialReply struct {
	conn net.Conn
	err  error
}

var _ io.Closer = (*LocalNetworkHelper)(nil)

type LocalNetworkHelper struct {
	unixConn            *net.UnixConn
	requestsUnprocessed chan dialRequest
	requestsProcessed   *xsync.Map[string, dialRequest]
	err                 atomic.Pointer[error]
}

// New starts a privileged part of the macOS "Local Network" permission
// helper as a child process and enables communication with it.
func New(ctx context.Context) (*LocalNetworkHelper, error) {
	localNetworkHelper := &LocalNetworkHelper{
		requestsUnprocessed: make(chan dialRequest),
		requestsProcessed:   xsync.NewMap[string, dialRequest](),
	}

	// Create a socketpair(2) for communicating with the helper process
	//
	// We could've used datagram socket to simplify message boundary handling,
	// but that would make the connection close detection impossible.
	socketPair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, err
	}

	// Set FD_CLOEXEC to prevent file descriptor leakage to the child process
	//
	// Golang normally sets this flag when using higher-level OS functions,
	// but this is not the case with unix/syscall packages.
	//
	// See https://github.com/golang/go/issues/37857#issuecomment-599174378 for more details.
	if _, err := unix.FcntlInt(uintptr(socketPair[0]), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
		return nil, fmt.Errorf("failed to set FD_CLOEXEC on a first socketpair(2) socket: %v", err)
	}
	if _, err := unix.FcntlInt(uintptr(socketPair[1]), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
		return nil, fmt.Errorf("failed to set FD_CLOEXEC on a second socketpair(2) socket: %v", err)
	}

	// Launch our executable as a child process
	//
	// We're specifying the CommandName argument,
	// so that the child will jump to Serve()
	// and will wait for us.
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}

	// #nosec G204 -- The executable is Orchard itself, with a fixed helper subcommand.
	cmd := exec.CommandContext(ctx, executable, CommandName)

	extraFile := os.NewFile(uintptr(socketPair[1]), "")

	cmd.ExtraFiles = []*os.File{
		extraFile,
	}

	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	cmd.WaitDelay = time.Second

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	// We can safely close the socketPair[1] now as it was inherited by the child
	if err := extraFile.Close(); err != nil {
		return nil, err
	}

	go func() {
		if err := cmd.Wait(); err != nil && !errors.Is(ctx.Err(), context.Canceled) {
			localNetworkHelper.err.CompareAndSwap(nil, &err)
		}
	}()

	// Convert our end of the socketpair(2) to a *unix.Conn
	file := os.NewFile(uintptr(socketPair[0]), "")

	conn, err := net.FileConn(file)
	if err != nil {
		return nil, err
	}

	// We can safely close the socketPair[0] now as it was dup(2)'ed by the net.FileConn
	if err := file.Close(); err != nil {
		return nil, err
	}

	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, fmt.Errorf("expected *net.UnixConn, got %T", conn)
	}
	localNetworkHelper.unixConn = unixConn

	go localNetworkHelper.handleRequests()
	go localNetworkHelper.handleResponses()

	return localNetworkHelper, nil
}

func (localNetworkHelper *LocalNetworkHelper) PrivilegedDialContext(
	ctx context.Context,
	network string,
	addr string,
) (net.Conn, error) {
	// Check for global local network error first
	if err := localNetworkHelper.err.Load(); err != nil {
		return nil, *err
	}

	replyCh := make(chan dialReply, 1)

	localNetworkHelper.requestsUnprocessed <- dialRequest{
		network: network,
		addr:    addr,
		replyCh: replyCh,
	}

	select {
	case reply := <-replyCh:
		return reply.conn, reply.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (localNetworkHelper *LocalNetworkHelper) Close() error {
	close(localNetworkHelper.requestsUnprocessed)

	return localNetworkHelper.unixConn.Close()
}

func (localNetworkHelper *LocalNetworkHelper) handleRequests() {
	for request := range localNetworkHelper.requestsUnprocessed {
		privilegedSocketRequest := socketRequest{
			Token:   uuid.New().String(),
			Network: request.network,
			Addr:    request.addr,
		}

		privilegedSocketRequestJSONBytes, err := json.Marshal(&privilegedSocketRequest)
		if err != nil {
			request.replyCh <- dialReply{
				err: fmt.Errorf("failed to marshal privileged socket request: %v", err),
			}

			continue
		}

		// We need mark the request as processed before we send it,
		// otherwise the handleResponses() will trip up because it
		// won't be able to find this request
		localNetworkHelper.requestsProcessed.Store(privilegedSocketRequest.Token, request)

		_, err = localNetworkHelper.unixConn.Write(privilegedSocketRequestJSONBytes)
		if err != nil {
			// Unmark the request as processed because send failed
			localNetworkHelper.requestsProcessed.Delete(privilegedSocketRequest.Token)

			request.replyCh <- dialReply{
				err: fmt.Errorf("failed to send privileged socket request: %v", err),
			}
		}
	}
}

func (localNetworkHelper *LocalNetworkHelper) handleResponses() {
	buf := make([]byte, responseBufferSize)
	oob := make([]byte, responseBufferSize)
	var pending []byte
	var pendingRights []int
	defer func() {
		for _, fd := range pendingRights {
			_ = unix.Close(fd)
		}
	}()

	for {
		n, oobn, flags, _, err := localNetworkHelper.unixConn.ReadMsgUnix(buf, oob)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}

			err = fmt.Errorf("failed to read from the local network helper: %w", err)

			localNetworkHelper.err.CompareAndSwap(nil, &err)

			return
		}
		if flags&unix.MSG_CTRUNC != 0 {
			err := errors.New("truncated ancillary data from the local network helper")
			localNetworkHelper.err.CompareAndSwap(nil, &err)

			return
		}
		if oobn > 0 {
			controlMessages, err := unix.ParseSocketControlMessage(oob[:oobn])
			if err != nil {
				err = fmt.Errorf("failed to parse socket control message: %w", err)
				localNetworkHelper.err.CompareAndSwap(nil, &err)

				return
			}

			for _, controlMessage := range controlMessages {
				if controlMessage.Header.Level != unix.SOL_SOCKET || controlMessage.Header.Type != unix.SCM_RIGHTS {
					err := fmt.Errorf(
						"unexpected socket control message level %d type %d",
						controlMessage.Header.Level,
						controlMessage.Header.Type,
					)
					localNetworkHelper.err.CompareAndSwap(nil, &err)

					return
				}

				rights, err := unix.ParseUnixRights(&controlMessage)
				if err != nil {
					err = fmt.Errorf("failed to parse unix rights: %w", err)
					localNetworkHelper.err.CompareAndSwap(nil, &err)

					return
				}
				pendingRights = append(pendingRights, rights...)
			}
		}

		// A stream read may end in the middle of a JSON response. Keep those bytes
		// until the remaining bytes arrive. File descriptors are queued separately
		// because recvmsg may return preceding stream bytes in the same read as
		// ancillary data; the read buffer does not expose the descriptor's offset.
		pending = append(pending, buf[:n]...)

		for len(pending) > 0 {
			decoder := json.NewDecoder(bytes.NewReader(pending))
			var privilegedSocketResponse socketResponse

			if err := decoder.Decode(&privilegedSocketResponse); err != nil {
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					break
				}

				err = fmt.Errorf("failed to unmarshal privileged socket response: %w", err)

				localNetworkHelper.err.CompareAndSwap(nil, &err)

				return
			}
			consumed := int(decoder.InputOffset())
			pending = pending[consumed:]

			processedRequest, ok := localNetworkHelper.requestsProcessed.LoadAndDelete(privilegedSocketResponse.Token)
			if !ok {
				err := fmt.Errorf("got response for a non-existent request %q", privilegedSocketResponse.Token)

				localNetworkHelper.err.CompareAndSwap(nil, &err)

				return
			}

			// The helper sends exactly one descriptor for each successful dial
			// response and none for errors. Stream order preserves that association,
			// even when recvmsg coalesces bytes from adjacent responses.
			fd := -1
			if privilegedSocketResponse.Error == "" && len(pendingRights) > 0 {
				fd = pendingRights[0]
				pendingRights = pendingRights[1:]
			}

			netConn, err := handleResponse(privilegedSocketResponse, fd)
			processedRequest.replyCh <- dialReply{
				conn: netConn,
				err:  err,
			}
		}
	}
}

func handleResponse(privilegedSocketResponse socketResponse, fd int) (net.Conn, error) {
	if privilegedSocketResponse.Error != "" {
		return nil, fmt.Errorf("%s", privilegedSocketResponse.Error)
	}
	if fd < 0 {
		return nil, errors.New("successful dial response is missing its socket descriptor")
	}

	netFile := os.NewFile(uintptr(fd), "")

	netConn, err := net.FileConn(netFile)
	if err != nil {
		_ = netFile.Close()

		return nil, fmt.Errorf("failed to convert netFile to netConn: %w", err)
	}

	// We can safely close the netFile now as it was dup(2)'ed by the net.FileConn
	if err := netFile.Close(); err != nil {
		return nil, fmt.Errorf("failed to close netFile: %w", err)
	}

	return netConn, nil
}
