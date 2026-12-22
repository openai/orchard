package controller

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const redacted = "REDACTED"

// isSensitiveQueryParameter reports whether a query parameter can carry a secret:
// the command line and the environment of an exec, and the session of a
// port-forward or an IP resolution rendezvous.
func isSensitiveQueryParameter(name string) bool {
	return name == "command" || name == "session" || strings.HasPrefix(name, "env[")
}

func redactQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}

	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return redacted
	}

	for name, vals := range values {
		if !isSensitiveQueryParameter(name) {
			continue
		}

		for i := range vals {
			vals[i] = redacted
		}
	}

	return values.Encode()
}

// accessLog logs each request as ginzap.Ginzap does, but with the values
// of the query parameters that can carry a secret redacted.
func accessLog(logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		query := redactQuery(c.Request.URL.RawQuery)

		c.Next()

		fields := []zap.Field{
			zap.Int("status", c.Writer.Status()),
			zap.String("method", c.Request.Method),
			zap.String("path", path),
			zap.String("query", query),
			zap.String("ip", c.ClientIP()),
			zap.String("user-agent", c.Request.UserAgent()),
			zap.Duration("latency", time.Since(start)),
		}

		if len(c.Errors) > 0 {
			for _, e := range c.Errors.Errors() {
				logger.Error(e, fields...)
			}

			return
		}

		logger.Info(path, fields...)
	}
}

// recoveryWithZap recovers from a panic as ginzap.RecoveryWithZap does,
// but logs the request's method and path instead of a dump of the
// request, which would include the Authorization header.
func recoveryWithZap(logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			err := recover()
			if err == nil {
				return
			}

			fields := []zap.Field{
				zap.Any("error", err),
				zap.String("method", c.Request.Method),
				zap.String("path", c.Request.URL.Path),
			}

			if isBrokenPipe(err) {
				// The connection is dead, so there is no status to write
				logger.Error(c.Request.URL.Path, fields...)

				if e, ok := err.(error); ok {
					_ = c.Error(e)
				}

				c.Abort()

				return
			}

			logger.Error("[Recovery from panic]", append(fields, zap.String("stack", string(debug.Stack())))...)
			c.AbortWithStatus(http.StatusInternalServerError)
		}()

		c.Next()
	}
}

func isBrokenPipe(err any) bool {
	var opErr *net.OpError

	e, ok := err.(error)
	if !ok || !errors.As(e, &opErr) {
		return false
	}

	var syscallErr *os.SyscallError
	if !errors.As(opErr.Err, &syscallErr) {
		return false
	}

	message := strings.ToLower(syscallErr.Error())

	return strings.Contains(message, "broken pipe") || strings.Contains(message, "connection reset by peer")
}
