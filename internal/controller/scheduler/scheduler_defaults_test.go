//nolint:testpackage // Exercise the scheduler's snapshot and update transaction.
package scheduler

import (
	"testing"
	"time"

	"github.com/cirruslabs/orchard/internal/controller/notifier"
	storepkg "github.com/cirruslabs/orchard/internal/controller/store"
	"github.com/cirruslabs/orchard/internal/controller/store/badger"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestSchedulingLoopUsesCurrentWorkerDefaults(t *testing.T) {
	for _, test := range []struct {
		name                      string
		defaultCPU, defaultMemory uint64
		cpu, memory               uint64
		wantCPU, wantMemory       uint64
	}{
		{name: "changed", defaultCPU: 8, defaultMemory: 16384, wantCPU: 8, wantMemory: 16384},
		{name: "cleared", wantCPU: 4, wantMemory: 8192},
		{name: "explicit", defaultCPU: 8, defaultMemory: 16384, cpu: 6, memory: 9000, wantCPU: 6, wantMemory: 9000},
	} {
		t.Run(test.name, func(t *testing.T) {
			logger := zap.NewNop().Sugar()
			base, err := badger.NewBadgerStore(t.TempDir(), true, logger)
			require.NoError(t, err)

			var worker v1.Worker
			worker.Name = "worker"
			worker.MachineID = "machine"
			worker.LastSeen = time.Now()
			worker.Arch = v1.ArchitectureARM64
			worker.Runtime = v1.RuntimeTart
			worker.Resources = v1.Resources{v1.ResourceTartVMs: 1}
			worker.DefaultCPU, worker.DefaultMemory = 2, 4096

			var vm v1.VM
			vm.Name, vm.UID = "pending", "pending-uid"
			vm.CreatedAt = time.Now()
			vm.Arch, vm.Runtime = worker.Arch, worker.Runtime
			vm.Status, vm.PowerState = v1.VMStatusPending, v1.PowerStateRunning
			vm.Resources = v1.Resources{v1.ResourceTartVMs: 1}
			vm.CPU, vm.Memory = test.cpu, test.memory

			require.NoError(t, base.Update(func(txn storepkg.Transaction) error {
				if err := txn.SetClusterSettings(v1.ClusterSettings{}); err != nil {
					return err
				}
				if err := txn.SetWorker(worker); err != nil {
					return err
				}
				return txn.SetVM(vm)
			}))

			store := &beforeUpdateStore{Store: base}
			store.beforeUpdate = func() error {
				// The same worker re-registers after the scheduler took its snapshot.
				worker.DefaultCPU, worker.DefaultMemory = test.defaultCPU, test.defaultMemory
				return base.Update(func(txn storepkg.Transaction) error {
					return txn.SetWorker(worker)
				})
			}
			scheduler, err := NewScheduler(store, notifier.NewNotifier(logger), time.Minute, logger)
			require.NoError(t, err)
			_, _, err = scheduler.schedulingLoopIteration()
			require.NoError(t, err)

			require.NoError(t, base.View(func(txn storepkg.Transaction) error {
				got, err := txn.GetVM(vm.Name)
				require.NoError(t, err)
				require.Equal(t, worker.Name, got.Worker)
				require.Equal(t, test.wantCPU, got.AssignedCPU)
				require.Equal(t, test.wantMemory, got.AssignedMemory)
				return nil
			}))
		})
	}
}
