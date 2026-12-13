package v1_test

import (
	"encoding/json"
	"testing"

	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/stretchr/testify/require"
)

func TestProvisioningOptsSpecification(t *testing.T) {
	var vm v1.VM
	require.NoError(t, json.Unmarshal([]byte(`{"runtime":"tart","provisioningOpts":"username=admin,password=admin"}`), &vm))
	require.Equal(t, "username=admin,password=admin", vm.ProvisioningOpts)
	require.NoError(t, vm.Validate())

	vm.OS = v1.OSLinux
	require.ErrorContains(t, vm.Validate(), "provisioningOpts is only supported for macOS VMs")

	vm.OS = v1.OSDarwin
	vm.Runtime = v1.RuntimeVetu
	require.ErrorContains(t, vm.Validate(), `does not support field "provisioningOpts"`)
	vm.ProvisioningOpts = ""
	require.NoError(t, vm.Validate())
}

func TestRedactProvisioningOpts(t *testing.T) {
	require.Equal(t, "", v1.RedactProvisioningOpts(""))
	require.Equal(t, "username=admin,password=********,enablesRemoteLogin=true",
		v1.RedactProvisioningOpts("username=admin,password=s3cr=t,enablesRemoteLogin=true"))
	require.Equal(t, "fullName=Admin", v1.RedactProvisioningOpts("fullName=Admin"))
}
