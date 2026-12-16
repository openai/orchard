package worker //nolint:testpackage // exercises UID routing and cleanup without a live VM

import (
	"testing"

	"github.com/cirruslabs/orchard/internal/worker/vmmanager"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const uidSharedVMName = "shared"

func TestStaleVMUIDCannotRouteToReplacement(t *testing.T) {
	worker := &Worker{vmm: vmmanager.New(), logger: zap.NewNop().Sugar()}
	replacement := &shutdownScriptTestVM{resource: v1.VM{Meta: v1.Meta{Name: uidSharedVMName}, UID: "replacement"}}
	worker.vmm.Put(replacement.OnDiskName(), replacement)
	// The fake has no IP method: any attempt to resolve/dial it would panic.
	conn, err := worker.handlePortForwardV2Inner(t.Context(), &v1.PortForwardAction{VMUID: "old", Port: 22})
	require.ErrorContains(t, err, "failed to get VM with UID")
	require.Nil(t, conn)
}

func TestOldVMDeletionPreservesSameNameReplacement(t *testing.T) {
	worker := &Worker{vmm: vmmanager.New(), logger: zap.NewNop().Sugar()}
	oldVM := &shutdownScriptTestVM{resource: v1.VM{Meta: v1.Meta{Name: uidSharedVMName}, UID: "old"}}
	replacement := &shutdownScriptTestVM{resource: v1.VM{Meta: v1.Meta{Name: uidSharedVMName}, UID: "replacement"}}
	worker.vmm.Put(oldVM.OnDiskName(), oldVM)
	worker.vmm.Put(replacement.OnDiskName(), replacement)
	require.NoError(t, worker.deleteVM(oldVM))
	require.True(t, oldVM.deleted.Load())
	require.False(t, replacement.deleted.Load())
	retained, ok := worker.vmm.Get(replacement.OnDiskName())
	require.True(t, ok)
	require.Same(t, replacement, retained)
}
