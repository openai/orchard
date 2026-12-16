//nolint:testpackage // Exercise the worker's actual heartbeat against a real controller.
package worker

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"testing"
	"time"

	"github.com/cirruslabs/orchard/internal/command/pause"
	"github.com/cirruslabs/orchard/internal/command/resume"
	"github.com/cirruslabs/orchard/internal/config"
	"github.com/cirruslabs/orchard/internal/controller"
	"github.com/cirruslabs/orchard/internal/worker/runtime"
	"github.com/cirruslabs/orchard/pkg/client"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const heartbeatTestWorkerName = "build-node-01"

type beforeWorkerWrite struct {
	hook func()
}

func (transport beforeWorkerWrite) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method != http.MethodGet {
		transport.hook()
	}

	return http.DefaultTransport.RoundTrip(request)
}

func TestWorkerHeartbeat(t *testing.T) {
	t.Setenv(config.OrchardServiceAccountName, "")
	t.Setenv(config.OrchardServiceAccountToken, "")

	// The controller's scheduler and Badger GC live until process exit.
	// Isolate them so repeated runs don't accumulate controllers.
	const child = "ORCHARD_TEST_HEARTBEAT"
	if os.Getenv(child) != "1" {
		executable, err := os.Executable()
		require.NoError(t, err)

		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		// #nosec G204 -- Run this test binary with a fixed test selection.
		cmd := exec.CommandContext(ctx, executable, "-test.run=^"+t.Name()+"$")
		cmd.Env = append(os.Environ(), child+"=1")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)

		return
	}

	ctx := t.Context()
	operator, address := startHeartbeatTestController(t)
	info, err := operator.Controller().Info(ctx)
	require.NoError(t, err)
	require.True(t, info.Capabilities.Has(v1.ControllerCapabilityWorkerHeartbeat))

	worker := newHeartbeatTestWorker(t, address, nil)
	machineID, err := worker.registerWorker(ctx)
	require.NoError(t, err)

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
			setHeartbeatTestSchedulingPaused(ctx, t, operator, test.initialPaused)

			// Complete the operator command after any heartbeat read but before its write.
			var operatorRan bool
			sender := newHeartbeatTestWorker(t, address, beforeWorkerWrite{hook: func() {
				operatorRan = true
				command := test.command()
				command.SetArgs([]string{"worker", heartbeatTestWorkerName})
				require.NoError(t, command.ExecuteContext(ctx))

				current, err := operator.Workers().Get(ctx, heartbeatTestWorkerName)
				require.NoError(t, err)
				require.Equal(t, test.wantPaused, current.SchedulingPaused)
			}})
			require.NoError(t, sender.updateWorker(ctx, machineID, info.Capabilities))
			require.True(t, operatorRan, "the operator command must run inside the heartbeat")

			current, err := operator.Workers().Get(ctx, heartbeatTestWorkerName)
			require.NoError(t, err)
			require.Equal(t, test.wantPaused, current.SchedulingPaused,
				"a heartbeat must not revert the operator's scheduling decision")
		})
	}

	for _, test := range []struct {
		name   string
		paused bool
	}{
		{name: "schedulable worker", paused: false},
		{name: "paused worker", paused: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			setHeartbeatTestSchedulingPaused(ctx, t, operator, test.paused)
			before, err := operator.Workers().Get(ctx, heartbeatTestWorkerName)
			require.NoError(t, err)

			require.NoError(t, worker.updateWorker(ctx, machineID, info.Capabilities))
			current, err := operator.Workers().Get(ctx, heartbeatTestWorkerName)
			require.NoError(t, err)
			require.True(t, current.LastSeen.After(before.LastSeen), "a heartbeat must advance LastSeen")
			before.LastSeen = current.LastSeen
			require.True(t, reflect.DeepEqual(before, current), "unexpected worker fields changed")
		})
	}

	t.Run("incomplete heartbeat", func(t *testing.T) {
		before, err := operator.Workers().Get(ctx, heartbeatTestWorkerName)
		require.NoError(t, err)
		for _, heartbeat := range []v1.WorkerHeartbeat{{MachineID: &machineID}, {LastSeen: time.Now()}} {
			err = operator.Workers().Heartbeat(ctx, heartbeatTestWorkerName, heartbeat)
			requireHeartbeatStatus(t, err, http.StatusBadRequest)
		}

		current, err := operator.Workers().Get(ctx, heartbeatTestWorkerName)
		require.NoError(t, err)
		require.True(t, reflect.DeepEqual(before, current), "unexpected worker fields changed")
	})

	t.Run("empty registered machine ID", func(t *testing.T) {
		const name = "build-node-02"
		_, err := operator.Workers().Create(ctx, v1.Worker{Name: name, SchedulingPaused: true})
		require.NoError(t, err)

		heartbeat := v1.WorkerHeartbeat{LastSeen: time.Now()}
		requireHeartbeatStatus(t, operator.Workers().Heartbeat(ctx, name, heartbeat), http.StatusBadRequest)

		emptyID := ""
		heartbeat.MachineID = &emptyID
		require.NoError(t, operator.Workers().Heartbeat(ctx, name, heartbeat))
		current, err := operator.Workers().Get(ctx, name)
		require.NoError(t, err)
		require.True(t, current.SchedulingPaused)
		require.True(t, current.LastSeen.Equal(heartbeat.LastSeen))
	})

	t.Run("different machine", func(t *testing.T) {
		before, err := operator.Workers().Get(ctx, heartbeatTestWorkerName)
		require.NoError(t, err)
		err = worker.updateWorker(ctx, "replacement-node", info.Capabilities)
		requireHeartbeatStatus(t, err, http.StatusConflict)

		current, err := operator.Workers().Get(ctx, heartbeatTestWorkerName)
		require.NoError(t, err)
		require.True(t, reflect.DeepEqual(before, current), "unexpected worker fields changed")
	})

	t.Run("deleted worker", func(t *testing.T) {
		require.NoError(t, operator.Workers().Delete(ctx, heartbeatTestWorkerName))
		err := worker.updateWorker(ctx, machineID, info.Capabilities)
		requireHeartbeatStatus(t, err, http.StatusNotFound)
		_, err = operator.Workers().Get(ctx, heartbeatTestWorkerName)
		requireHeartbeatStatus(t, err, http.StatusNotFound)
	})
}

func requireHeartbeatStatus(t *testing.T, err error, status int) {
	var apiError *client.APIError
	require.ErrorAs(t, err, &apiError)
	require.Equal(t, status, apiError.StatusCode)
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
	t.Setenv(config.OrchardURL, orchardController.Address())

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

func setHeartbeatTestSchedulingPaused(ctx context.Context, t *testing.T, operator *client.Client, paused bool) {
	worker, err := operator.Workers().Get(ctx, heartbeatTestWorkerName)
	require.NoError(t, err)

	worker.SchedulingPaused = paused
	_, err = operator.Workers().Update(ctx, *worker)
	require.NoError(t, err)
}
