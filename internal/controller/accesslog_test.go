//nolint:testpackage // the middleware is not exported
package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestRedactQuery(t *testing.T) {
	require.Equal(t, "", redactQuery(""))
	require.Equal(t, "command=REDACTED&env%5BTOKEN%5D=REDACTED&wait=10",
		redactQuery("command=curl+-H+secret&env[TOKEN]=secret&wait=10"))
	require.Equal(t, "errorMessage=&session=REDACTED", redactQuery("session=abc&errorMessage="))
	require.Equal(t, "REDACTED", redactQuery("command=%zz"))
}

func TestAccessLogRedactsQuery(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)

	engine := gin.New()
	engine.Use(accessLog(zap.New(core)))
	engine.GET("/v1/vms/:name/exec", func(c *gin.Context) {
		// The handler still sees the parameters as they were sent
		require.Equal(t, "echo secret", c.Query("command"))
		c.Status(http.StatusOK)
	})

	request := httptest.NewRequest(http.MethodGet, "/v1/vms/vm/exec?command=echo+secret&env[TOKEN]=secret&wait=5", nil)
	engine.ServeHTTP(httptest.NewRecorder(), request)

	entries := logs.All()
	require.Len(t, entries, 1)
	require.Equal(t, "command=REDACTED&env%5BTOKEN%5D=REDACTED&wait=5", entries[0].ContextMap()["query"])
	require.NotContains(t, entries[0].ContextMap()["query"], "secret")
}

func TestRecoveryWithZapLeavesHeadersOut(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)

	engine := gin.New()
	engine.Use(recoveryWithZap(zap.New(core)))
	engine.GET("/v1/panic", func(*gin.Context) {
		panic("boom")
	})

	request := httptest.NewRequest(http.MethodGet, "/v1/panic", nil)
	request.SetBasicAuth("service-account", "secret")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusInternalServerError, recorder.Code)

	entries := logs.All()
	require.Len(t, entries, 1)

	fields := entries[0].ContextMap()
	require.Equal(t, "/v1/panic", fields["path"])
	require.NotContains(t, fields, "request")

	for _, value := range fields {
		if s, ok := value.(string); ok {
			require.NotContains(t, s, "Authorization")
			require.NotContains(t, s, "Basic ")
		}
	}
}
