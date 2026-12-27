package set_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cirruslabs/orchard/internal/command/set"
	"github.com/cirruslabs/orchard/internal/config"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/stretchr/testify/require"
)

func TestSetClusterSettingsReplacesHostDirPolicies(t *testing.T) {
	clusterSettings := v1.ClusterSettings{
		HostDirPolicies:  []v1.HostDirPolicy{{PathPrefix: "/Users/ci"}},
		SchedulerProfile: v1.SchedulerProfileDistributeLoad,
	}

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodPut {
			clusterSettings = v1.ClusterSettings{}
			_ = json.NewDecoder(request.Body).Decode(&clusterSettings)
		}

		_ = json.NewEncoder(writer).Encode(clusterSettings)
	}))
	t.Cleanup(server.Close)

	t.Setenv("ORCHARD_HOME", t.TempDir())
	t.Setenv(config.OrchardURL, server.URL)

	setHostDirPolicies := func(value string) {
		cmd := set.NewCommand()
		cmd.SetArgs([]string{"cluster-settings", "--host-dir-policies=" + value})
		require.NoError(t, cmd.Execute())
	}

	setHostDirPolicies("/Users/ci:ro,/tmp")
	require.Equal(t, []v1.HostDirPolicy{
		{PathPrefix: "/Users/ci", ReadOnly: true},
		{PathPrefix: "/tmp"},
	}, clusterSettings.HostDirPolicies)
	require.Equal(t, v1.SchedulerProfileDistributeLoad, clusterSettings.SchedulerProfile)

	setHostDirPolicies("")
	require.Empty(t, clusterSettings.HostDirPolicies)
}
