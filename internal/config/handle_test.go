package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cirruslabs/orchard/internal/config"
	"github.com/stretchr/testify/require"
)

func setupHome(t *testing.T) string {
	t.Helper()

	home := t.TempDir()
	t.Setenv("ORCHARD_HOME", home)

	for _, name := range []string{
		config.OrchardURL,
		config.OrchardServiceAccountName,
		config.OrchardServiceAccountToken,
	} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}

	return home
}

func TestDefaultContextFromEnvironmentDoesNotTouchHome(t *testing.T) {
	home := setupHome(t)
	t.Setenv(config.OrchardURL, "https://controller.example.com:6120")
	t.Setenv(config.OrchardServiceAccountName, "env-account")
	t.Setenv(config.OrchardServiceAccountToken, "env-token")

	handle, err := config.NewHandle()
	require.NoError(t, err)

	defaultContext, err := handle.DefaultContext()
	require.NoError(t, err)
	require.Equal(t, config.Context{
		URL:                 "https://controller.example.com:6120",
		ServiceAccountName:  "env-account",
		ServiceAccountToken: "env-token",
	}, defaultContext)

	entries, err := os.ReadDir(home)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestDefaultContextFromEnvironmentKeepsSavedFields(t *testing.T) {
	setupHome(t)

	handle, err := config.NewHandle()
	require.NoError(t, err)
	require.NoError(t, handle.CreateContext("production", config.Context{
		URL:                 "https://saved.example.com:6120",
		Certificate:         config.Base64("certificate"),
		ServiceAccountName:  "saved-account",
		ServiceAccountToken: "saved-token",
	}, false))

	t.Setenv(config.OrchardURL, "https://controller.example.com:6120")

	defaultContext, err := handle.DefaultContext()
	require.NoError(t, err)
	require.Equal(t, config.Context{
		URL:                 "https://controller.example.com:6120",
		Certificate:         config.Base64("certificate"),
		ServiceAccountName:  "saved-account",
		ServiceAccountToken: "saved-token",
	}, defaultContext)
}

func TestDefaultContextIsSavedWithoutEnvironment(t *testing.T) {
	home := setupHome(t)

	handle, err := config.NewHandle()
	require.NoError(t, err)

	defaultContext, err := handle.DefaultContext()
	require.NoError(t, err)
	require.Equal(t, "http://127.0.0.1:6120", defaultContext.URL)
	require.FileExists(t, filepath.Join(home, ".orchard", "orchard.yml"))
}
