//nolint:testpackage // Exercise the worker's actual heartbeat against a real controller.
package worker

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cirruslabs/orchard/internal/command/pause"
	"github.com/cirruslabs/orchard/internal/command/resume"
	"github.com/cirruslabs/orchard/internal/controller"
	"github.com/cirruslabs/orchard/internal/worker/runtime"
	"github.com/cirruslabs/orchard/pkg/client"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const heartbeatTestWorkerName = "build-node-01"

// beforeWorkerWrite runs an armed hook once, immediately before the next request
// that writes the worker resource. For a read-modify-write heartbeat that is
// after its read and before its write.
type beforeWorkerWrite struct {
	mu   sync.Mutex
	hook func()
}

func (transport *beforeWorkerWrite) arm(hook func()) {
	transport.mu.Lock()
	defer transport.mu.Unlock()

	transport.hook = hook
}

func (transport *beforeWorkerWrite) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method != http.MethodGet && strings.Contains(request.URL.Path, "/workers") {
		transport.mu.Lock()
		hook := transport.hook
		transport.hook = nil
		transport.mu.Unlock()

		if hook != nil {
			hook()
		}
	}

	return http.DefaultTransport.RoundTrip(request)
}

func TestHeartbeatPreservesConcurrentOperatorPause(t *testing.T) {
	for _, test := range []struct {
		name          string
		initialPaused bool
		command       func() *cobra.Command
		wantPaused    bool
	}{
		{name: "pause", initialPaused: false, command: pause.NewCommand, wantPaused: true},
		{name: "resume", initialPaused: true, command: resume.NewCommand, wantPaused: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			operator, address := startHeartbeatTestController(t)
			transport := &beforeWorkerWrite{}
			worker := newHeartbeatTestWorker(t, address, transport)

			require.NoError(t, worker.registerWorker(ctx))
			setHeartbeatTestSchedulingPaused(t, operator, test.initialPaused)

			var operatorRan bool
			transport.arm(func() {
				operatorRan = true

				// The real operator command, run to completion inside the heartbeat's window.
				command := test.command()
				command.SetArgs([]string{"worker", heartbeatTestWorkerName})
				if err := command.ExecuteContext(ctx); err != nil {
					t.Errorf("operator command failed: %v", err)
				}

				current, err := operator.Workers().Get(ctx, heartbeatTestWorkerName)
				if err != nil {
					t.Errorf("reading worker after operator command: %v", err)
					return
				}
				if current.SchedulingPaused != test.wantPaused {
					t.Errorf("operator command did not take effect before the heartbeat's write")
				}
			})
			require.NoError(t, worker.updateWorker(ctx))
			require.True(t, operatorRan, "the operator command must run inside the heartbeat")

			current, err := operator.Workers().Get(ctx, heartbeatTestWorkerName)
			require.NoError(t, err)
			require.Equal(t, test.wantPaused, current.SchedulingPaused,
				"a heartbeat must not revert the operator's scheduling decision")
		})
	}
}

func TestHeartbeatRefreshesLastSeenAndKeepsSchedulingState(t *testing.T) {
	for _, test := range []struct {
		name   string
		paused bool
	}{
		{name: "schedulable worker", paused: false},
		{name: "paused worker", paused: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			operator, address := startHeartbeatTestController(t)
			worker := newHeartbeatTestWorker(t, address, nil)

			require.NoError(t, worker.registerWorker(ctx))
			setHeartbeatTestSchedulingPaused(t, operator, test.paused)

			before, err := operator.Workers().Get(ctx, heartbeatTestWorkerName)
			require.NoError(t, err)

			require.NoError(t, worker.updateWorker(ctx))

			current, err := operator.Workers().Get(ctx, heartbeatTestWorkerName)
			require.NoError(t, err)
			require.Equal(t, test.paused, current.SchedulingPaused)
			require.True(t, current.LastSeen.After(before.LastSeen), "a heartbeat must advance LastSeen")
			require.Equal(t, worker.labels, current.Labels)
			require.Equal(t, worker.resources, current.Resources)
		})
	}
}

// startHeartbeatTestController runs a real controller and points the
// operator commands at it through ORCHARD_URL.
func startHeartbeatTestController(t *testing.T) (*client.Client, string) {
	t.Setenv("ORCHARD_HOME", t.TempDir())

	dataDir, err := controller.NewDataDir(t.TempDir())
	require.NoError(t, err)
	orchardController, err := controller.New(
		controller.WithDataDir(dataDir),
		controller.WithListenAddr("127.0.0.1:0"),
		controller.WithInsecureAuthDisabled(),
		controller.WithLogger(zap.NewNop()),
	)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	runResult := make(chan error, 1)
	go func() {
		runResult <- orchardController.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()

		select {
		case err := <-runResult:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				t.Errorf("controller failed: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("controller did not stop")
		}
	})
	t.Setenv("ORCHARD_URL", orchardController.Address())

	operator, err := client.New(client.WithAddress(orchardController.Address()))
	require.NoError(t, err)

	return operator, orchardController.Address()
}

func newHeartbeatTestWorker(t *testing.T, address string, transport http.RoundTripper) *Worker {
	workerClient, err := client.New(
		client.WithAddress(address),
		client.WithHTTPClient(&http.Client{Transport: transport, Timeout: 10 * time.Second}),
	)
	require.NoError(t, err)

	return &Worker{
		name:      heartbeatTestWorkerName,
		client:    workerClient,
		labels:    v1.Labels{"pool": "macos-release"},
		resources: v1.Resources{v1.ResourceTartVMs: 2},
		runtime:   runtime.NewTart(DefaultVMStopTimeoutSeconds),
		logger:    zap.NewNop().Sugar(),
	}
}

func setHeartbeatTestSchedulingPaused(t *testing.T, operator *client.Client, paused bool) {
	worker, err := operator.Workers().Get(t.Context(), heartbeatTestWorkerName)
	require.NoError(t, err)

	worker.SchedulingPaused = paused
	_, err = operator.Workers().Update(t.Context(), *worker)
	require.NoError(t, err)
}
