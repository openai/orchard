//go:build unix

//nolint:testpackage // White-box stream tests need the helper's private socket and request state.
package localnetworkhelper

import (
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/puzpuzpuz/xsync/v4"
	"golang.org/x/sys/unix"
)

func TestSplitHelperErrorResponse(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	connFile := os.NewFile(uintptr(pair[0]), "receiver")
	peerFile := os.NewFile(uintptr(pair[1]), "sender")
	conn, err := net.FileConn(connFile)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := net.FileConn(peerFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := connFile.Close(); err != nil {
		t.Fatal(err)
	}
	if err := peerFile.Close(); err != nil {
		t.Fatal(err)
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		t.Fatal("receiver is not a Unix connection")
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close receiver: %v", err)
		}
	}()
	defer func() {
		if err := peer.Close(); err != nil {
			t.Errorf("close sender: %v", err)
		}
	}()
	h := &LocalNetworkHelper{unixConn: unixConn, requestsProcessed: xsync.NewMap[string, dialRequest]()}
	replyCh := make(chan dialReply, 1)
	h.requestsProcessed.Store("token", dialRequest{replyCh: replyCh})
	go h.handleResponses()
	_, err = peer.Write([]byte(`{"token":"tok`))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	_, err = peer.Write([]byte(`en","error":"expected"}`))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case reply := <-replyCh:
		if reply.err == nil || reply.err.Error() != "expected" {
			t.Fatalf("reply: %+v", reply)
		}
	case <-time.After(time.Second):
		if e := h.err.Load(); e != nil {
			t.Fatalf("reader failed on split response: %v", *e)
		}
		t.Fatal("response lost")
	}
}

func TestSplitHelperResponseWithDescriptor(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	receiverFile := os.NewFile(uintptr(pair[0]), "receiver")
	senderFile := os.NewFile(uintptr(pair[1]), "sender")
	receiver, err := net.FileConn(receiverFile)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := net.FileConn(senderFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := receiverFile.Close(); err != nil {
		t.Fatal(err)
	}
	if err := senderFile.Close(); err != nil {
		t.Fatal(err)
	}
	receiverUnixConn, ok := receiver.(*net.UnixConn)
	if !ok {
		t.Fatal("receiver is not a Unix connection")
	}
	senderUnixConn, ok := sender.(*net.UnixConn)
	if !ok {
		t.Fatal("sender is not a Unix connection")
	}
	defer func() {
		if err := receiver.Close(); err != nil {
			t.Errorf("close receiver: %v", err)
		}
	}()
	defer func() {
		if err := sender.Close(); err != nil {
			t.Errorf("close sender: %v", err)
		}
	}()
	socket, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	raw, err := socket.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var rights []byte
	if err := raw.Control(func(fd uintptr) { rights = unix.UnixRights(int(fd)) }); err != nil {
		t.Fatal(err)
	}
	h := &LocalNetworkHelper{unixConn: receiverUnixConn, requestsProcessed: xsync.NewMap[string, dialRequest]()}
	replyCh := make(chan dialReply, 1)
	h.requestsProcessed.Store("token", dialRequest{replyCh: replyCh})
	go h.handleResponses()
	_, _, err = senderUnixConn.WriteMsgUnix([]byte(`{"token":"tok`), rights, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-replyCh:
		t.Fatal("incomplete response delivered")
	case <-time.After(20 * time.Millisecond):
	}
	_, err = sender.Write([]byte(`en","error":""}`))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case reply := <-replyCh:
		if reply.err != nil || reply.conn == nil {
			t.Fatalf("reply: %+v", reply)
		}
		if err := reply.conn.Close(); err != nil {
			t.Errorf("close received connection: %v", err)
		}
	case <-time.After(time.Second):
		if e := h.err.Load(); e != nil {
			t.Fatalf("reader failed on split response: %v", *e)
		}
		t.Fatal("response lost")
	}
}

func TestDescriptorAfterSplitResponseRemainsWithItsResponse(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	receiverFile := os.NewFile(uintptr(pair[0]), "receiver")
	senderFile := os.NewFile(uintptr(pair[1]), "sender")
	receiver, err := net.FileConn(receiverFile)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := net.FileConn(senderFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := receiverFile.Close(); err != nil {
		t.Fatal(err)
	}
	if err := senderFile.Close(); err != nil {
		t.Fatal(err)
	}
	receiverUnixConn, ok := receiver.(*net.UnixConn)
	if !ok {
		t.Fatal("receiver is not a Unix connection")
	}
	senderUnixConn, ok := sender.(*net.UnixConn)
	if !ok {
		t.Fatal("sender is not a Unix connection")
	}
	defer func() {
		if err := receiver.Close(); err != nil {
			t.Errorf("close receiver: %v", err)
		}
	}()
	defer func() {
		if err := sender.Close(); err != nil {
			t.Errorf("close sender: %v", err)
		}
	}()

	socket, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := socket.Close(); err != nil {
			t.Errorf("close UDP socket: %v", err)
		}
	}()
	raw, err := socket.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var rights []byte
	if err := raw.Control(func(fd uintptr) { rights = unix.UnixRights(int(fd)) }); err != nil {
		t.Fatal(err)
	}

	h := &LocalNetworkHelper{unixConn: receiverUnixConn, requestsProcessed: xsync.NewMap[string, dialRequest]()}
	firstReply := make(chan dialReply, 1)
	secondReply := make(chan dialReply, 1)
	h.requestsProcessed.Store("first", dialRequest{replyCh: firstReply})
	h.requestsProcessed.Store("second", dialRequest{replyCh: secondReply})
	go h.handleResponses()

	firstError := strings.Repeat("x", responseBufferSize+100)
	firstResponse := []byte(`{"token":"first","error":"` + firstError + `"}`)
	_, err = sender.Write(firstResponse)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = senderUnixConn.WriteMsgUnix([]byte(`{"token":"second","error":""}`), rights, nil)
	if err != nil {
		t.Fatal(err)
	}

	select {
	case reply := <-firstReply:
		if reply.err == nil || reply.err.Error() != firstError {
			t.Fatalf("first reply: %+v", reply)
		}
	case <-time.After(time.Second):
		t.Fatal("first response lost")
	}
	select {
	case reply := <-secondReply:
		if reply.err != nil || reply.conn == nil {
			t.Fatalf("second reply lost its descriptor: %+v", reply)
		}
		if err := reply.conn.Close(); err != nil {
			t.Errorf("close received connection: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("second response lost")
	}
}
