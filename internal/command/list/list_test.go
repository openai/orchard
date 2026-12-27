package list_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/cirruslabs/orchard/internal/command/list"
	"github.com/cirruslabs/orchard/internal/config"
	"github.com/stretchr/testify/require"
)

func TestListQuiet(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(`[{"name":"first"},{"name":"second"}]`))
	}))
	defer server.Close()

	t.Setenv("ORCHARD_HOME", t.TempDir())
	t.Setenv(config.OrchardURL, server.URL)

	for _, resource := range []string{"workers", "vms", "service-accounts"} {
		t.Run(resource, func(t *testing.T) {
			stdout, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
			require.NoError(t, err)
			defer stdout.Close()

			originalStdout := os.Stdout
			os.Stdout = stdout
			defer func() { os.Stdout = originalStdout }()

			command := list.NewCommand()
			command.SetArgs([]string{resource, "-q"})
			require.NoError(t, command.Execute())

			output, err := os.ReadFile(stdout.Name())
			require.NoError(t, err)
			require.Equal(t, "first\nsecond\n", string(output))
		})
	}
}
