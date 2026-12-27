package client_test

import (
	"testing"
	"testing/synctest"

	"github.com/cirruslabs/orchard/pkg/client"
	"github.com/stretchr/testify/require"
)

func TestEventStreamerUnused(t *testing.T) {
	api, err := client.New(client.WithAddress("http://localhost"))
	require.NoError(t, err)

	// A VM without a startup script never runs the code that closes the stream.
	synctest.Test(t, func(t *testing.T) {
		api.VMs().StreamEvents("no-startup-script")
	})
}
