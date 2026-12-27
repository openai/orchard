package sshserver_test

import (
	"crypto/ed25519"
	"net"
	"testing"
	"time"

	"github.com/cirruslabs/orchard/internal/controller/notifier"
	"github.com/cirruslabs/orchard/internal/controller/rendezvous"
	"github.com/cirruslabs/orchard/internal/controller/sshserver"
	storepkg "github.com/cirruslabs/orchard/internal/controller/store"
	"github.com/cirruslabs/orchard/internal/controller/store/badger"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
)

func TestRejectChannelWhenWorkerIsUnavailable(t *testing.T) {
	logger := zap.NewNop().Sugar()

	store, err := badger.NewBadgerStore(t.TempDir(), true, logger)
	require.NoError(t, err)
	require.NoError(t, store.Update(func(txn storepkg.Transaction) error {
		return txn.SetVM(v1.VM{
			Name:   "test-vm",
			UID:    "test-uid",
			Worker: "disconnected-worker",
		})
	}))

	_, privateKey, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(privateKey)
	require.NoError(t, err)

	server, err := sshserver.NewSSHServer("127.0.0.1:0", signer, store,
		rendezvous.New[rendezvous.ResultWithErrorMessage[net.Conn]](),
		notifier.NewNotifier(logger), true, logger)
	require.NoError(t, err)

	go server.Run()

	client, err := ssh.Dial("tcp", server.Address(), &ssh.ClientConfig{
		//nolint:gosec // the server is started by this test
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	require.NoError(t, err)
	defer client.Close()

	dialErrCh := make(chan error, 1)

	go func() {
		_, err := client.Dial("tcp", "test-vm:22")
		dialErrCh <- err
	}()

	select {
	case err := <-dialErrCh:
		var openChannelError *ssh.OpenChannelError
		require.ErrorAs(t, err, &openChannelError)
		require.Equal(t, ssh.ConnectionFailed, openChannelError.Reason)
	case <-time.After(10 * time.Second):
		t.Fatal("the channel was neither accepted nor rejected")
	}
}
