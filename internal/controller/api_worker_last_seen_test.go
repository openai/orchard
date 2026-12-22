//nolint:testpackage // Exercise the real HTTP routes with the production store.
package controller

import (
	"net/http/httptest"
	"testing"
	"time"

	storepkg "github.com/cirruslabs/orchard/internal/controller/store"
	"github.com/cirruslabs/orchard/internal/controller/store/badger"
	"github.com/cirruslabs/orchard/pkg/client"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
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
	var worker v1.Worker
	worker.Name = lastSeenWorkerFixture
	worker.LastSeen = lastSeen
	require.NoError(t, store.Update(func(txn storepkg.Transaction) error {
		return txn.SetWorker(worker)
	}))

	// What "orchard pause worker" does
	current, err := apiClient.Workers().Get(ctx, lastSeenWorkerFixture)
	require.NoError(t, err)
	current.SchedulingPaused = true
	updated, err := apiClient.Workers().Update(ctx, *current)
	require.NoError(t, err)

	require.True(t, updated.SchedulingPaused)
	require.True(t, storedLastSeen(t, store).Equal(lastSeen))
	require.True(t, updated.Offline(3*time.Minute))
}

//nolint:ireturn // The store constructor returns the store interface.
func startLastSeenTestController(t *testing.T) (storepkg.Store, *client.Client) {
	logger := zap.NewNop().Sugar()

	store, err := badger.NewBadgerStore(t.TempDir(), true, logger)
	require.NoError(t, err)

	controller := &Controller{store: store, logger: logger, insecureAuthDisabled: true}
	server := httptest.NewServer(controller.initAPI())
	t.Cleanup(server.Close)

	apiClient, err := client.New(client.WithAddress(server.URL), client.WithHTTPClient(server.Client()))
	require.NoError(t, err)

	return store, apiClient
}

func storedLastSeen(t *testing.T, store storepkg.Store) time.Time {
	var lastSeen time.Time

	require.NoError(t, store.View(func(txn storepkg.Transaction) error {
		worker, err := txn.GetWorker(lastSeenWorkerFixture)
		if err != nil {
			return err
		}
		lastSeen = worker.LastSeen

		return nil
	}))

	return lastSeen
}
