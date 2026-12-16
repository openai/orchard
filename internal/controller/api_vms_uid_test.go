package controller //nolint:testpackage // exercises internal transaction and session boundaries

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	storepkg "github.com/cirruslabs/orchard/internal/controller/store"
	"github.com/cirruslabs/orchard/internal/responder"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const (
	uidNameParam   = "name"
	uidOwnedVMName = "own-vm"
)

// This store replaces the VM at a transaction boundary, like a concurrent
// delete/create between the caller's observation and its mutation.
type uidTestStore struct {
	storepkg.Store

	vm           *v1.VM
	beforeUpdate func()
	afterView    func()
	deletedUID   string
}
type uidTestTxn struct {
	storepkg.Transaction

	db *uidTestStore
}

func (s *uidTestStore) View(cb func(storepkg.Transaction) error) error {
	err := cb(&uidTestTxn{db: s})
	if s.afterView != nil {
		s.afterView()
	}
	return err
}

func (s *uidTestStore) Update(cb func(storepkg.Transaction) error) error {
	if s.beforeUpdate != nil {
		s.beforeUpdate()
	}
	return cb(&uidTestTxn{db: s})
}

func (tx *uidTestTxn) GetVM(string) (*v1.VM, error) {
	if tx.db.vm == nil {
		return nil, storepkg.ErrNotFound
	}
	vm := *tx.db.vm
	return &vm, nil
}

func (tx *uidTestTxn) DeleteVM(string) error {
	tx.db.vm = nil
	return nil
}

func (tx *uidTestTxn) DeleteEvents(scope ...string) error {
	tx.db.deletedUID = scope[1]
	return nil
}

func uidVM(uid string) *v1.VM {
	vm := &v1.VM{UID: uid, Status: v1.VMStatusRunning}
	vm.Name = "vm"
	return vm
}

func uidCall(t *testing.T, uid, query string, handler func(*gin.Context) responder.Responder) int {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/?"+query, nil)
	ctx.Params = gin.Params{{Key: uidNameParam, Value: "vm"}, {Key: "uid", Value: uid}}
	ctx.Set(ctxServiceAccountKey, &v1.ServiceAccount{Roles: []v1.ServiceAccountRole{v1.ServiceAccountRoleComputeWrite}})
	handler(ctx).Respond(ctx)
	ctx.Writer.WriteHeaderNow()
	return recorder.Code
}

func TestDeleteVMUIDChecksInsideMutation(t *testing.T) {
	db := &uidTestStore{vm: uidVM("old")}
	controller := &Controller{store: db, logger: zap.NewNop().Sugar()}
	db.beforeUpdate = func() { db.vm = uidVM("replacement") }
	require.Equal(t, http.StatusPreconditionFailed, uidCall(t, "old", "", controller.deleteVM))
	require.Equal(t, "replacement", db.vm.UID)
	require.Empty(t, db.deletedUID)
	db.beforeUpdate = nil
	require.Equal(t, http.StatusOK, uidCall(t, "replacement", "", controller.deleteVM))
	require.Nil(t, db.vm)
	require.Equal(t, "replacement", db.deletedUID)
	require.Equal(t, http.StatusNotFound, uidCall(t, "replacement", "", controller.deleteVM))
	db.vm = uidVM("legacy")
	require.Equal(t, http.StatusOK, uidCall(t, "", "", controller.deleteVM))
}

func TestExecVMUIDRejectsReplacementBeforeSessionLookup(t *testing.T) {
	db := &uidTestStore{vm: uidVM("replacement")}
	// Nil SSH clients and registry ensure a mismatch cannot reach either path.
	controller := &Controller{store: db, logger: zap.NewNop().Sugar()}
	for _, query := range []string{"command=id", "command=id&session=shared", "session=shared"} {
		require.Equal(t, http.StatusPreconditionFailed, uidCall(t, "old", query, controller.execVM))
	}
}

func TestWaitForVMUIDNeverFollowsReplacement(t *testing.T) {
	db := &uidTestStore{vm: uidVM("old")}
	db.vm.Status = v1.VMStatusPending
	controller := &Controller{store: db, logger: zap.NewNop().Sugar()}
	db.afterView = func() { db.vm = uidVM("replacement") }
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	vm, response := controller.waitForVMWithUID(ctx, "vm", "old")
	require.Nil(t, vm)
	recorder := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(recorder)
	response.Respond(ginCtx)
	require.Equal(t, http.StatusPreconditionFailed, recorder.Code)
}

func TestResolvedVMRemainsUIDPinnedAfterReplacement(t *testing.T) {
	db := &uidTestStore{vm: uidVM("old")}
	controller := &Controller{store: db, logger: zap.NewNop().Sugar()}
	db.afterView = func() { db.vm = uidVM("replacement") }
	vm, response := controller.waitForVMWithUID(t.Context(), "vm", "old")
	require.Nil(t, response)
	require.Equal(t, "old", vm.UID)
	require.Equal(t, "replacement", db.vm.UID)
}

func TestExecSessionRegistrySeparatesVMIncarnations(t *testing.T) {
	registry := newExecSessionRegistry()
	oldKey := execSessionKey{vmName: "vm", vmUID: "old", sessionID: "shared"}
	newKey := execSessionKey{vmName: "vm", vmUID: "replacement", sessionID: "shared"}
	oldSession, _, err := registry.getOrCreate(t.Context(), oldKey, func() (*execSession, error) {
		return newManualExecSessionForTest(oldKey, registry), nil
	})
	require.NoError(t, err)
	_, ok := registry.get(newKey)
	require.False(t, ok)
	newSession, created, err := registry.getOrCreate(t.Context(), newKey, func() (*execSession, error) {
		return newManualExecSessionForTest(newKey, registry), nil
	})
	require.NoError(t, err)
	require.True(t, created)
	registry.remove(oldKey, oldSession)
	retained, ok := registry.get(newKey)
	require.True(t, ok)
	require.Same(t, newSession, retained)
	oldSession.cancel()
	newSession.cancel()
}

func TestUIDRoutesRefuseWorkerAccounts(t *testing.T) {
	controller, _ := workerScopeController()
	for _, handler := range []func(*gin.Context) responder.Responder{controller.execVM, controller.deleteVM} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/?command=id", nil)
		ctx.Params = gin.Params{{Key: uidNameParam, Value: uidOwnedVMName}, {Key: "uid", Value: "old"}}
		ctx.Set(ctxServiceAccountKey, workerScopeAccount("worker-a"))
		handler(ctx).Respond(ctx)
		ctx.Writer.WriteHeaderNow()
		require.Equal(t, http.StatusForbidden, recorder.Code)
	}
}
