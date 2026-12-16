package vmmanager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/cirruslabs/orchard/internal/worker/endpoint"
	"github.com/cirruslabs/orchard/internal/worker/hostprocess"
	"github.com/cirruslabs/orchard/internal/worker/ondiskname"
	"github.com/cirruslabs/orchard/pkg/client"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/puzpuzpuz/xsync/v4"
)

type VM interface {
	vmNetwork
	vmLifecycle
	vmShutdown

	Resource() v1.VM
	SetResource(vmResource v1.VM)
	OnDiskName() ondiskname.OnDiskName
	ImageFQN() *string
	HostProcessSet() *hostprocess.Set
}

type vmNetwork interface {
	UpdateSoftnetPolicy(ctx context.Context, allow []string, block []string) error
	SetWireGuard(ctx context.Context, wireGuard v1.WireGuardSpec) (*v1.WireGuardStatus, error)
	ClearWireGuard(ctx context.Context) error
	EndpointSet() *endpoint.Set
	IP(ctx context.Context) (string, error)
}

type vmShutdown interface {
	// RunShutdownScript runs the VM's ShutdownScript (if any) over SSH.
	//
	// It must respect ctx and return once it's done, even if the script itself
	// hasn't finished, so that callers can bound how long they wait for it
	// before proceeding with deletion regardless of the outcome.
	RunShutdownScript(ctx context.Context) error
}

type vmLifecycle interface {
	Started() bool
	Status() v1.VMStatus
	StatusMessage() string
	Err() error
	Conditions() []v1.Condition
	Running() bool

	Start(eventStreamer *client.EventStreamer)
	Suspend() <-chan error
	Stop() <-chan error
	Delete() error
}

//nolint:tagliatelle // The Tart and Vetu CLI JSON fields are capitalized.
type VMInfo struct {
	Name    string `json:"Name"`
	Source  string `json:"Source"`
	State   string `json:"State"`
	Running bool   `json:"Running"`
}

type VMManager struct {
	vms *xsync.Map[ondiskname.OnDiskName, VM]
}

func New() *VMManager {
	return &VMManager{
		vms: xsync.NewMap[ondiskname.OnDiskName, VM](),
	}
}

func (vmm *VMManager) Exists(key ondiskname.OnDiskName) bool {
	_, ok := vmm.vms.Load(key)

	return ok
}

func (vmm *VMManager) Get(key ondiskname.OnDiskName) (VM, bool) {
	vm, ok := vmm.vms.Load(key)

	return vm, ok
}

func (vmm *VMManager) Put(key ondiskname.OnDiskName, vm VM) {
	vmm.vms.Store(key, vm)
}

func (vmm *VMManager) Delete(key ondiskname.OnDiskName) {
	vmm.vms.Delete(key)
}

func (vmm *VMManager) Len() int {
	return vmm.vms.Size()
}

func (vmm *VMManager) List() []VM {
	var vms []VM

	vmm.vms.Range(func(odn ondiskname.OnDiskName, vm VM) bool {
		vms = append(vms, vm)

		return true
	})

	return vms
}

// DiskExists checks the directory entries because the runtime inventory can omit unreadable guests.
func DiskExists(onDiskName ondiskname.OnDiskName, runtimeName string) (bool, error) {
	runtimeHome, ok := os.LookupEnv(strings.ToUpper(runtimeName) + "_HOME")
	if !ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return false, err
		}

		runtimeHome = filepath.Join(home, "."+runtimeName)
	}

	entries, err := os.ReadDir(filepath.Join(runtimeHome, "vms"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	canonical := onDiskName.String()
	for _, entry := range entries {
		name, err := ondiskname.Parse(entry.Name())
		if entry.Name() == canonical || (err == nil && name == onDiskName) {
			return true, nil
		}
	}

	return false, nil
}
