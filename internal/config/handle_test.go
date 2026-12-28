package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cirruslabs/orchard/internal/config"
	"github.com/stretchr/testify/require"
)

func TestCreateContextWithEmptyContexts(t *testing.T) {
	for _, contents := range []string{"contexts:\n", "contexts: null\n", "contexts: {}\n"} {
		t.Run(contents, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("ORCHARD_HOME", home)
			handle, err := config.NewHandle()
			require.NoError(t, err)
			path := filepath.Join(home, ".orchard", "orchard.yml")
			require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))

			first := config.Context{URL: "https://first.example"}
			require.NoError(t, handle.CreateContext("first", first, false))
			require.NoError(t, handle.CreateContext("second", config.Context{URL: "https://second.example"}, false))

			saved, err := handle.Config()
			require.NoError(t, err)
			require.Len(t, saved.Contexts, 2)
			current, ok := saved.RetrieveDefaultContext()
			require.True(t, ok)
			require.Equal(t, first, current)
		})
	}
}
