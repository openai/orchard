//nolint:testpackage // Exercise the real HTTP routes with the production store.
package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	storepkg "github.com/cirruslabs/orchard/internal/controller/store"
	"github.com/cirruslabs/orchard/internal/controller/store/badger"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestDeleteMissingResource(t *testing.T) {
	logger := zap.NewNop().Sugar()

	store, err := badger.NewBadgerStore(t.TempDir(), true, logger)
	require.NoError(t, err)

	require.NoError(t, store.Update(func(txn storepkg.Transaction) error {
		if err := txn.SetWorker(v1.Worker{Meta: v1.Meta{Name: "existing"}}); err != nil {
			return err
		}

		return txn.SetServiceAccount(&v1.ServiceAccount{Meta: v1.Meta{Name: "existing"}})
	}))

	controller := &Controller{store: store, logger: logger, insecureAuthDisabled: true}
	engine := controller.initAPI()

	for _, resource := range []string{"workers", "service-accounts"} {
		t.Run(resource, func(t *testing.T) {
			deleteResource := func(name string) int {
				request := httptest.NewRequestWithContext(t.Context(), http.MethodDelete,
					"/v1/"+resource+"/"+name, nil)
				response := httptest.NewRecorder()
				engine.ServeHTTP(response, request)

				return response.Code
			}

			require.Equal(t, http.StatusNotFound, deleteResource("missing"))
			require.Equal(t, http.StatusOK, deleteResource("existing"))
			require.Equal(t, http.StatusNotFound, deleteResource("existing"))
		})
	}
}
