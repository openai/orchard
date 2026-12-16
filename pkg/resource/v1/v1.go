package v1

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

var errSoftnetBridgedConflict = errors.New("cannot combine Softnet and bridged networking")

// Meta is a common set of fields that apply to all resources managed by the Controller.
type Meta struct {
	// Name is a human-readable resource identifier populated by the Worker or Client.
	//
	// There can't be multiple resources with the same Name in the DB at any given time.
	Name string `json:"name,omitempty"`

	// CreatedAt is a useful field for scheduler prioritization.
	//
	// It is populated by the Controller with the current time
	// when receiving a POST request.
	CreatedAt time.Time `json:"createdAt,omitempty"`

	// Version is a resource version used internally to implement WatchVM().
	Version uint64 `json:"version,omitempty"`
}

type VM struct {
	Image           string          `json:"image,omitempty"`
	ImagePullPolicy ImagePullPolicy `json:"imagePullPolicy,omitempty"`
	CPU             uint64          `json:"cpu,omitempty"`
	Memory          uint64          `json:"memory,omitempty"`
	DiskSize        uint64          `json:"diskSize,omitempty"`
	RootDiskOpts    string          `json:"rootDiskOpts,omitempty"`
	NetBridged      string          `json:"net-bridged,omitempty"`
	Headless        bool            `json:"headless,omitempty"`
	Nested          bool            `json:"nested,omitempty"`
	Audio           bool            `json:"audio,omitempty"`
	Clipboard       bool            `json:"clipboard,omitempty"`

	VMSpec
	VMSpecReadOnly
	VMState

	// Status field is used to track the lifecycle of the VM associated with this resource.
	Status        VMStatus `json:"status,omitempty"`
	StatusMessage string   `json:"status_message,omitempty"`

	// Worker field is set by the Controller to assign this VM to a specific Worker.
	Worker string `json:"worker,omitempty"`

	// AssignedCPU is set by the Controller when the VM is scheduled.
	//
	// It's set to CPU when CPU non-zero, otherwise the value is taken from
	// Worker's DefaultCPU field. If Worker's DefaultCPU field is zero, it defaults
	// to 4.
	AssignedCPU uint64 `json:"assignedCPU,omitempty"`
	// AssignedMemory is set by the Controller
	//
	// It's set to Memory when Memory non-zero, otherwise the value is taken from
	// Worker's DefaultCPU field. If Worker's DefaultCPU field is zero, it defaults
	// to 8192.
	AssignedMemory uint64 `json:"assignedMemory,omitempty"`

	Username      string    `json:"username,omitempty"`
	Password      string    `json:"password,omitempty"`
	StartupScript *VMScript `json:"startup_script,omitempty"`

	// ShutdownScript is run over SSH right before the VM is stopped and deleted,
	// symmetric to StartupScript.
	//
	// It's fail-open: if it errors out or exceeds ShutdownScriptTimeoutSeconds,
	// the Worker logs the failure and proceeds with deletion anyway.
	ShutdownScript *VMScript `json:"shutdown_script,omitempty"`

	// ShutdownScriptTimeoutSeconds bounds how long the Worker waits for
	// ShutdownScript to finish before proceeding with deletion anyway.
	//
	// Defaults to DefaultShutdownScriptTimeoutSeconds when zero.
	ShutdownScriptTimeoutSeconds uint64 `json:"shutdown_script_timeout_seconds,omitempty"`

	RestartPolicy RestartPolicy `json:"restart_policy,omitempty"`
	RestartedAt   time.Time     `json:"restarted_at,omitempty"`
	RestartCount  uint64        `json:"restart_count,omitempty"`

	// RandomSerial controls whether the worker will run the
	// "tart set --random-serial" when instantiating this VM.
	RandomSerial bool `json:"randomSerial,omitempty"`

	// UID is a useful field for avoiding data races within a single Name.
	//
	// It is populated by the Controller when receiving a POST request.
	UID string `json:"uid,omitempty"`

	// Resources required by this VM.
	Resources Resources `json:"resources,omitempty"`

	// Labels required by this VM.
	Labels Labels `json:"labels,omitempty"`

	// HostDir is a list of host directories to be mounted to the VM.
	HostDirs []HostDir `json:"hostDirs,omitempty"`

	// ImageFQN is a fully qualified name of the Image that it is populated
	// by the worker using "tart fqn" command after it had pulled the image.
	ImageFQN string `json:"image_fqn,omitempty"`

	ScheduledAt time.Time `json:"scheduled_at,omitempty"`
	StartedAt   time.Time `json:"started_at,omitempty"`

	// TTLSeconds, when non-zero, is the maximum duration (in seconds) that
	// this VM is allowed to stay alive, measured from CreatedAt.
	//
	// Once a VM has been alive longer than its TTL, the Controller deletes
	// it exactly as if "orchard delete vm <name>" had been called. Orchard
	// does not recreate the VM afterwards — that's the caller's job.
	TTLSeconds uint64 `json:"ttl_seconds,omitempty"`

	// Generation is incremented by the controller each time
	// the resource's specification is changed.
	//
	// At some point we'll move Generation field to the Metadata
	// structure as it can be useful for other resources too.
	Generation uint64 `json:"generation"`

	Meta
}

func (vm *VM) SetVersion(version uint64) {
	vm.Version = version
}

func (vm *VM) Match(filter Filter) bool {
	switch filter.Path {
	case "worker":
		return vm.Worker == filter.Value
	default:
		return false
	}
}

func (vm *VM) SSHUsername() string {
	if vm.Username != "" {
		return vm.Username
	}

	return "admin"
}

func (vm *VM) SSHPassword() string {
	if vm.Password != "" {
		return vm.Password
	}

	return "admin"
}

// DefaultShutdownScriptTimeoutSeconds is used when ShutdownScriptTimeoutSeconds is unset.
const DefaultShutdownScriptTimeoutSeconds = 600

// ShutdownScriptTimeout returns the configured ShutdownScriptTimeoutSeconds as a
// time.Duration, falling back to DefaultShutdownScriptTimeoutSeconds when unset.
func (vm *VM) ShutdownScriptTimeout() time.Duration {
	if vm.ShutdownScriptTimeoutSeconds == 0 {
		return DefaultShutdownScriptTimeoutSeconds * time.Second
	}

	return time.Duration(vm.ShutdownScriptTimeoutSeconds) * time.Second
}

func (vm *VM) IsScheduled() bool {
	if ConditionExists(vm.Conditions, ConditionTypeScheduled) {
		return ConditionIsTrue(vm.Conditions, ConditionTypeScheduled)
	} else {
		return vm.Worker != ""
	}
}

func (vm *VM) Validate() error {
	if vm.SoftnetEnabled() && vm.NetBridged != "" {
		return errSoftnetBridgedConflict
	}

	return vm.validateSpec()
}

func (vm *VM) validateSpec() error {
	if vm.StartupScript != nil {
		if err := vm.StartupScript.Transport.Validate(); err != nil {
			return err
		}

		// Tart Guest Agent transport is only supported on the Tart runtime
		if vm.StartupScript.Transport == VMScriptTransportTartGuestAgent && vm.Runtime != RuntimeTart {
			return fmt.Errorf("runtime %q does not support startup script transport %q",
				vm.Runtime, vm.StartupScript.Transport)
		}
	}

	unsupportedFieldError := func(field string) error {
		return fmt.Errorf("runtime %q does not support field %q", vm.Runtime, field)
	}

	switch vm.Runtime {
	case RuntimeVetu:
		if len(vm.HostProcesses) != 0 {
			return unsupportedFieldError("hostProcesses")
		}
		if vm.NetSoftnetDeprecated || vm.NetSoftnet {
			return unsupportedFieldError("netSoftnet")
		}
		if len(vm.NetSoftnetAllow) != 0 {
			return unsupportedFieldError("netSoftnetAllow")
		}
		if len(vm.NetSoftnetBlock) != 0 {
			return unsupportedFieldError("netSoftnetBlock")
		}
		if len(vm.HostDirs) != 0 {
			return unsupportedFieldError("hostDirs")
		}
		if vm.Suspendable {
			return unsupportedFieldError("suspendable")
		}
		if vm.USBAccessories {
			return unsupportedFieldError("usbAccessories")
		}
		if vm.RootDiskOpts != "" {
			return unsupportedFieldError("rootDiskOpts")
		}
	}

	if vm.WireGuard != nil {
		if !vm.SoftnetEnabled() {
			return errors.New("WireGuard configuration requires Softnet")
		}

		return vm.WireGuard.Validate()
	}

	return nil
}

func (vm *VM) ValidateSpecUpdate(requested *VM) error {
	if err := requested.validateSpec(); err != nil {
		return err
	}

	// Enable for optimistic concurrency control based on the "uid" field
	if requested.UID != "" && requested.UID != vm.UID {
		return errors.New("VM UID does not match")
	}

	// The network and power state checks below apply only when adding or reconfiguring a tunnel
	if requested.WireGuard != nil && !SemanticallyEqual(vm.WireGuard, requested.WireGuard) {
		if vm.NetBridged != "" {
			return errSoftnetBridgedConflict
		}

		if !vm.SoftnetEnabled() || requested.PowerState != PowerStateRunning {
			return errors.New("WireGuard configuration requires a running or pending Softnet VM")
		}
	}

	return nil
}

func (vm *VM) ValidateStateUpdate(report *VM) error {
	// A stale report can clear the gateway even after the configuration has been removed
	if vm.WireGuard != nil || vm.ObservedWireGuard != nil {
		switch {
		case vm.Worker == "":
			return errors.New("VM has no assigned worker")
		case report.Worker != vm.Worker:
			return errors.New("VM worker does not match")
		case report.Generation != vm.Generation:
			return errors.New("VM generation does not match")
		}
	}

	observed := report.ObservedWireGuard
	if observed == nil {
		return nil
	}

	// The worker may repeat the last observation until Softnet confirms removal
	if vm.ObservedWireGuard != nil && *observed == *vm.ObservedWireGuard {
		return nil
	}
	if vm.WireGuard == nil {
		return errors.New("VM has no WireGuard configuration")
	}

	return observed.Validate()
}

type VMSpec struct {
	// OS defines the operating system used by a VM.
	//
	// Previously only Darwin was supported,
	// so this field defaults to that when not set.
	OS OS `json:"os,omitempty"`

	// Arch defines the hardware architecture to use for a VM.
	//
	// Previously, only Tart on arm64 was supported,
	// so this field defaults to that when not set.
	Arch Architecture `json:"arch,omitempty"`

	// Runtime defines the runtime to use for a VM.
	//
	// Previously, only Tart on arm64 was supported,
	// so this field defaults to that when not set.
	Runtime Runtime `json:"runtime,omitempty"`

	WireGuard            *WireGuardSpec `json:"wireGuard,omitempty"`
	HostProcesses        []HostProcess  `json:"hostProcesses,omitempty"`
	Endpoints            []EndpointSpec `json:"endpoints,omitempty"`
	NetSoftnetDeprecated bool           `json:"net-softnet,omitempty"` //nolint:tagliatelle // legacy JSON key
	NetSoftnet           bool           `json:"netSoftnet,omitempty"`
	NetSoftnetAllow      []string       `json:"netSoftnetAllow,omitempty"`
	NetSoftnetBlock      []string       `json:"netSoftnetBlock,omitempty"`
	Suspendable          bool           `json:"suspendable,omitempty"`
	USBAccessories       bool           `json:"usbAccessories,omitempty"`
	PowerState           PowerState     `json:"powerState,omitempty"`
}

// SemanticallyEqual treats omitted and explicitly empty collections as equal.
func SemanticallyEqual[T any](current, desired T) bool {
	return cmp.Equal(current, desired, cmpopts.EquateEmpty())
}

func (vm VMSpec) HostProcessesEqual(other VMSpec) bool {
	// Treat omitted and explicitly empty host process collections as the same specification
	return cmp.Equal(vm.HostProcesses, other.HostProcesses, cmpopts.EquateEmpty())
}

func (vm VMSpec) SoftnetEnabled() bool {
	return vm.NetSoftnetDeprecated || vm.NetSoftnet ||
		len(vm.NetSoftnetAllow) != 0 || len(vm.NetSoftnetBlock) != 0
}

func (vm VMSpec) SoftnetPolicyChanged(other VMSpec) bool {
	return !slices.Equal(vm.NetSoftnetAllow, other.NetSoftnetAllow) ||
		!slices.Equal(vm.NetSoftnetBlock, other.NetSoftnetBlock)
}

type VMSpecReadOnly struct {
	LocalName string `json:"localName,omitempty"`

	// Deprecated: use LocalName instead.
	TartName string `json:"tartName,omitempty"`
}

type VMState struct {
	ObservedWireGuard *WireGuardStatus `json:"observedWireGuard,omitempty"`

	// ObservedGeneration corresponds to the Generation of VM specification
	// on which the worker had acted upon.
	ObservedGeneration uint64 `json:"observedGeneration"`

	// ObservedEndpoints contains the current endpoint statuses.
	ObservedEndpoints []EndpointStatus `json:"observedEndpoints,omitempty"`

	Conditions []Condition `json:"conditions,omitempty"`
}

type OS string

const (
	OSDarwin OS = "darwin"
	OSLinux  OS = "linux"
)

func NewOSFromString(osRaw string) (OS, error) {
	switch osRaw {
	case "", string(OSDarwin):
		return OSDarwin, nil
	case string(OSLinux):
		return OSLinux, nil
	default:
		return "", fmt.Errorf("unsupported OS: %q", osRaw)
	}
}

func (os *OS) UnmarshalJSON(data []byte) error {
	var osRaw string

	if err := json.Unmarshal(data, &osRaw); err != nil {
		return err
	}

	parsedOS, err := NewOSFromString(osRaw)
	if err != nil {
		return err
	}

	*os = parsedOS

	return nil
}

type Architecture string

const (
	ArchitectureARM64 Architecture = "arm64"
	ArchitectureAMD64 Architecture = "amd64"
)

func NewArchitectureFromString(rawArch string) (Architecture, error) {
	switch rawArch {
	case "", string(ArchitectureARM64):
		return ArchitectureARM64, nil
	case string(ArchitectureAMD64):
		return ArchitectureAMD64, nil
	default:
		return "", fmt.Errorf("unsupported architecture: %q", rawArch)
	}
}

func (arch *Architecture) UnmarshalJSON(data []byte) error {
	var rawArch string

	if err := json.Unmarshal(data, &rawArch); err != nil {
		return err
	}

	parsedArch, err := NewArchitectureFromString(rawArch)
	if err != nil {
		return err
	}

	*arch = parsedArch

	return nil
}

type Runtime string

const (
	RuntimeTart Runtime = "tart"
	RuntimeVetu Runtime = "vetu"
)

func NewRuntimeFromString(rawRuntime string) (Runtime, error) {
	switch rawRuntime {
	case "", string(RuntimeTart):
		return RuntimeTart, nil
	case string(RuntimeVetu):
		return RuntimeVetu, nil
	default:
		return "", fmt.Errorf("unsupported runtime: %q", rawRuntime)
	}
}

func (runtime *Runtime) UnmarshalJSON(data []byte) error {
	var rawRuntime string

	if err := json.Unmarshal(data, &rawRuntime); err != nil {
		return err
	}

	parsedRuntime, err := NewRuntimeFromString(rawRuntime)
	if err != nil {
		return err
	}

	*runtime = parsedRuntime

	return nil
}

type PowerState string

const (
	PowerStateRunning   PowerState = "running"
	PowerStateStopped   PowerState = "stopped"
	PowerStateSuspended PowerState = "suspended"
)

func (powerState PowerState) Valid() bool {
	switch powerState {
	case PowerStateRunning, PowerStateStopped, PowerStateSuspended:
		return true
	default:
		return false
	}
}

func (powerState PowerState) TerminalState() bool {
	return powerState != PowerStateRunning
}

type Event struct {
	Kind      EventKind `json:"kind,omitempty"`
	Timestamp int64     `json:"timestamp,omitempty"`
	Payload   string    `json:"payload,omitempty"`
}

type EventKind string

const (
	EventKindLogLine EventKind = "log_line"
)

type VMScript struct {
	ScriptContent string            `json:"script_content,omitempty"`
	Env           map[string]string `json:"env,omitempty"`

	// Transport defaults to SSH when omitted.
	Transport VMScriptTransport `json:"transport,omitempty"`
}

type VMScriptTransport string

const (
	VMScriptTransportSSH            VMScriptTransport = "ssh"
	VMScriptTransportTartGuestAgent VMScriptTransport = "tart-guest-agent"
)

func (transport VMScriptTransport) Validate() error {
	switch transport {
	case "", VMScriptTransportSSH, VMScriptTransportTartGuestAgent:
		return nil
	default:
		return fmt.Errorf("unsupported startup script transport %q", transport)
	}
}

func (vm VM) TerminalState() bool {
	return vm.Status == VMStatusFailed
}

type VMStatus string

func (vmStatus VMStatus) String() string {
	return string(vmStatus)
}

const (
	// VMStatusPending is set by the Controller for all newly-created VM resources.
	VMStatusPending VMStatus = "pending"

	// VMStatusRunning is set by the Worker once it starts running
	// the Virtual Machine associated with this VM resource.
	VMStatusRunning VMStatus = "running"

	// VMStatusFailed is set by both the Controller and the Worker to indicate a failure
	// that prevented the VM resource from reaching the VMStatusRunning state.
	VMStatusFailed VMStatus = "failed"
)

type ControllerCapability string

const (
	ControllerCapabilityRPCV1           ControllerCapability = "rpc-v1"
	ControllerCapabilityRPCV2           ControllerCapability = "rpc-v2"
	ControllerCapabilityVMStateEndpoint ControllerCapability = "vm-state-endpoint"
)

type ControllerCapabilities []ControllerCapability

func (controllerCapabilities ControllerCapabilities) Has(capability ControllerCapability) bool {
	for _, controllerCapability := range controllerCapabilities {
		if controllerCapability == capability {
			return true
		}
	}

	return false
}

type ControllerInfo struct {
	Version      string                 `json:"version,omitempty"`
	Commit       string                 `json:"commit,omitempty"`
	Capabilities ControllerCapabilities `json:"capabilities,omitempty"`
}
