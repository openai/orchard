//nolint:testpackage // Exercise the real HTTP routes with the production store.
package controller

import (
	"net/http/httptest"
	"testing"

	storepkg "github.com/cirruslabs/orchard/internal/controller/store"
	"github.com/cirruslabs/orchard/internal/controller/store/badger"
	"github.com/cirruslabs/orchard/pkg/client"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestCheckCredentials(t *testing.T) {
	const (
		accountName  = "test-account"
		accountToken = "test-token"
	)

	testCases := []struct {
		name                 string
		accountName          string
		accountToken         string
		insecureAuthDisabled bool
		allowed              bool
	}{
		{name: "valid", accountName: accountName, accountToken: accountToken, allowed: true},
		{name: "no credentials", allowed: true},
		{name: "wrong token", accountName: accountName, accountToken: "wrong"},
		{name: "unknown account", accountName: "unknown", accountToken: accountToken},
		{name: "wrong token with authentication disabled", accountName: accountName, accountToken: "wrong",
			insecureAuthDisabled: true, allowed: true},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			logger := zap.NewNop().Sugar()

			store, err := badger.NewBadgerStore(t.TempDir(), true, logger)
			require.NoError(t, err)

			require.NoError(t, store.Update(func(txn storepkg.Transaction) error {
				return txn.SetServiceAccount(&v1.ServiceAccount{
					Meta:  v1.Meta{Name: accountName},
					Token: accountToken,
				})
			}))

			controller := &Controller{
				store:                store,
				logger:               logger,
				insecureAuthDisabled: testCase.insecureAuthDisabled,
			}

			server := httptest.NewServer(controller.initAPI())
			t.Cleanup(server.Close)

			apiClient, err := client.New(
				client.WithAddress(server.URL),
				client.WithCredentials(testCase.accountName, testCase.accountToken),
				client.WithHTTPClient(server.Client()),
			)
			require.NoError(t, err)

			err = apiClient.Check(t.Context())
			if testCase.allowed {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, client.ErrAPI)
				require.ErrorContains(t, err, "401 Unauthorized")
			}
		})
	}
}
