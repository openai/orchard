//nolint:testpackage // Exercise the real HTTP routes with the production store.
package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cirruslabs/orchard/internal/command/pause"
	"github.com/cirruslabs/orchard/internal/command/resume"
	"github.com/cirruslabs/orchard/internal/config"
	storepkg "github.com/cirruslabs/orchard/internal/controller/store"
	"github.com/cirruslabs/orchard/internal/controller/store/badger"
	"github.com/cirruslabs/orchard/pkg/client"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const lastSeenWorkerFixture = "skewed-worker"

func TestWorkerLastSeenUsesControllerClock(t *testing.T) {
	for _, test := range []struct {
		name string
		skew time.Duration
	}{
		{name: "worker clock behind", skew: -time.Hour},
		{name: "worker clock ahead", skew: time.Hour},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			store, apiClient := startLastSeenTestController(t)

			before := time.Now()
			_, err := apiClient.Workers().Create(ctx, v1.Worker{
				Name:     lastSeenWorkerFixture,
				LastSeen: time.Now().Add(test.skew),
			})
			require.NoError(t, err)
			require.WithinRange(t, storedLastSeen(t, store), before, time.Now())

			// The heartbeat is a read followed by a write, see Worker.updateWorker()
			worker, err := apiClient.Workers().Get(ctx, lastSeenWorkerFixture)
			require.NoError(t, err)
			worker.LastSeen = time.Now().Add(test.skew)

			before = time.Now()
			_, err = apiClient.Workers().Update(ctx, *worker)
			require.NoError(t, err)
			require.WithinRange(t, storedLastSeen(t, store), before, time.Now())
		})
	}
}

func TestWorkerWriteBackDoesNotRefreshLastSeen(t *testing.T) {
	ctx := t.Context()
	store, apiClient := startLastSeenTestController(t)

	// A worker that has been silent for an hour
	lastSeen := time.Now().Add(-time.Hour)
	setStoredWorker(t, store, lastSeen, false)

	// What a client that updates the whole worker object does
	current, err := apiClient.Workers().Get(ctx, lastSeenWorkerFixture)
	require.NoError(t, err)
	current.SchedulingPaused = true
	updated, err := apiClient.Workers().Update(ctx, *current)
	require.NoError(t, err)

	require.True(t, updated.SchedulingPaused)
	require.True(t, storedLastSeen(t, store).Equal(lastSeen))
	require.True(t, updated.Offline(3*time.Minute))
}

func TestPauseAndResumeDoNotRefreshLastSeen(t *testing.T) {
	for _, test := range []struct {
		name       string
		newCommand func() *cobra.Command
		wantPaused bool
	}{
		{name: "pause", newCommand: pause.NewCommand, wantPaused: true},
		{name: "resume", newCommand: resume.NewCommand, wantPaused: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			// The last heartbeat arrives after the command has read the worker,
			// and the worker is long offline by the time the command writes it
			firstSeen := time.Now().Add(-2 * time.Hour)
			lastSeen := firstSeen.Add(time.Hour)

			var store storepkg.Store
			store, server := startLastSeenTestServer(t, func(request *http.Request) {
				if request.Method == http.MethodPut {
					setStoredWorker(t, store, lastSeen, !test.wantPaused)
				}
			})
			setStoredWorker(t, store, firstSeen, !test.wantPaused)

			t.Setenv("ORCHARD_HOME", t.TempDir())
			t.Setenv(config.OrchardURL, server.URL)
			t.Setenv(config.OrchardServiceAccountName, "")
			t.Setenv(config.OrchardServiceAccountToken, "")

			command := test.newCommand()
			command.SetArgs([]string{"worker", lastSeenWorkerFixture})
			require.NoError(t, command.ExecuteContext(t.Context()))

			worker := storedWorker(t, store)
			require.Equal(t, test.wantPaused, worker.SchedulingPaused)
			require.True(t, worker.LastSeen.Equal(lastSeen))
			require.True(t, worker.Offline(3*time.Minute))
		})
	}
}

//nolint:ireturn // The store constructor returns the store interface.
func startLastSeenTestController(t *testing.T) (storepkg.Store, *client.Client) {
	store, server := startLastSeenTestServer(t, func(*http.Request) {})

	apiClient, err := client.New(client.WithAddress(server.URL), client.WithHTTPClient(server.Client()))
	require.NoError(t, err)

	return store, apiClient
}

// startLastSeenTestServer calls beforeRequest before the controller handles each request.
//
//nolint:ireturn // The store constructor returns the store interface.
func startLastSeenTestServer(
	t *testing.T,
	beforeRequest func(request *http.Request),
) (storepkg.Store, *httptest.Server) {
	logger := zap.NewNop().Sugar()

	store, err := badger.NewBadgerStore(t.TempDir(), true, logger)
	require.NoError(t, err)

	controller := &Controller{store: store, logger: logger, insecureAuthDisabled: true}
	api := controller.initAPI()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		beforeRequest(request)
		api.ServeHTTP(writer, request)
	}))
	t.Cleanup(server.Close)

	return store, server
}

func setStoredWorker(t *testing.T, store storepkg.Store, lastSeen time.Time, paused bool) {
	var worker v1.Worker
	worker.Name = lastSeenWorkerFixture
	worker.LastSeen = lastSeen
	worker.SchedulingPaused = paused
	require.NoError(t, store.Update(func(txn storepkg.Transaction) error {
		return txn.SetWorker(worker)
	}))
}

func storedLastSeen(t *testing.T, store storepkg.Store) time.Time {
	return storedWorker(t, store).LastSeen
}

func storedWorker(t *testing.T, store storepkg.Store) *v1.Worker {
	var worker *v1.Worker

	require.NoError(t, store.View(func(txn storepkg.Transaction) error {
		var err error
		worker, err = txn.GetWorker(lastSeenWorkerFixture)

		return err
	}))

	return worker
}
