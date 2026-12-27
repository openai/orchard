package vmmanager_test

import (
	"context"
	"crypto/ed25519"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cirruslabs/orchard/internal/dialer"
	"github.com/cirruslabs/orchard/internal/worker/vmmanager"
	"github.com/cirruslabs/orchard/internal/worker/vmmanager/base"
	"github.com/cirruslabs/orchard/internal/worker/vmmanager/tart"
	"github.com/cirruslabs/orchard/internal/worker/vmmanager/vetu"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
)

func TestStartupScriptInterrupted(t *testing.T) {
	const tartCommand, vetuCommand = "tart", "vetu"

	newTart := func(resource v1.VM, dialer dialer.Dialer) vmmanager.VM {
		return tart.NewVM(resource, nil, nil, dialer, false, zap.NewNop().Sugar(), 5)
	}
	newVetu := func(resource v1.VM, dialer dialer.Dialer) vmmanager.VM {
		return vetu.NewVM(resource, nil, nil, dialer, zap.NewNop().Sugar(), 5)
	}
	stop := func(_ *testing.T, vm vmmanager.VM, _ func()) { vm.Stop() }
	suspend := func(t *testing.T, vm vmmanager.VM, finishRun func()) {
		t.Helper()

		require.NoError(t, <-vm.Suspend())
		finishRun()
		require.Eventually(t, func() bool {
			return v1.ConditionIsFalse(vm.Conditions(), v1.ConditionTypeRunning) &&
				v1.ConditionIsFalse(vm.Conditions(), v1.ConditionTypeSuspending)
		}, stopTestTimeout, 5*time.Millisecond, "the run did not finish")
	}

	for _, test := range []struct {
		name      string
		command   string
		new       func(v1.VM, dialer.Dialer) vmmanager.VM
		interrupt func(t *testing.T, vm vmmanager.VM, finishRun func())
		wantErr   bool
	}{
		{name: "tart/stopping", command: tartCommand, new: newTart, interrupt: stop},
		{name: "tart/suspended", command: tartCommand, new: newTart, interrupt: suspend},
		{name: "tart/connection lost", command: tartCommand, new: newTart, wantErr: true},
		{name: "vetu/stopping", command: vetuCommand, new: newVetu, interrupt: stop},
		{name: "vetu/connection lost", command: vetuCommand, new: newVetu, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := installStopTestCommand(t, test.command)
			release := func(name string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
			}

			guest, scriptStarted := startScriptSSHServer(t)
			vm := test.new(v1.VM{
				Name:          "script-test",
				UID:           "test-uid",
				Image:         "source-image",
				StartupScript: &v1.VMScript{ScriptContent: "sleep 60"},
			}, guest)
			t.Cleanup(func() {
				release("run.release")
				release("stop.release")
				<-vm.Stop()
			})

			var disconnect func()

			select {
			case disconnect = <-scriptStarted:
			case <-time.After(stopTestTimeout):
				t.Fatal("startup script did not start")
			}

			if test.interrupt != nil {
				test.interrupt(t, vm, func() { release("run.release") })
			}

			disconnect()

			if test.wantErr {
				require.Eventually(t, func() bool { return vm.Err() != nil }, stopTestTimeout, 5*time.Millisecond)
				require.ErrorIs(t, vm.Err(), base.ErrVMFailed)
			} else {
				require.Never(t, func() bool { return vm.Err() != nil }, 500*time.Millisecond, 5*time.Millisecond)
			}
		})
	}
}

// startScriptSSHServer emulates a guest that never finishes its startup script. Once the script
// is started, the returned channel receives a function that drops the guest's SSH connection.
func startScriptSSHServer(t *testing.T) (dialer.DialFunc, <-chan func()) {
	t.Helper()

	_, privateKey, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(privateKey)
	require.NoError(t, err)

	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	scriptStarted := make(chan func(), 1)

	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		_, newChannels, requests, err := ssh.NewServerConn(conn, config)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(requests)

		for newChannel := range newChannels {
			_, channelRequests, err := newChannel.Accept()
			if err != nil {
				return
			}

			for request := range channelRequests {
				_ = request.Reply(request.Type == "shell", nil)
				scriptStarted <- func() { _ = conn.Close() }
			}
		}
	}()

	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, listener.Addr().String())
	}, scriptStarted
}
