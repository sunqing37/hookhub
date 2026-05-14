package server

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/gin-gonic/gin"
)

// SlogAccessLog returns a gin middleware that emits one structured log per
// request through slog. The logger is expected to already carry the desired
// [tag] (e.g. logger.With("tag", "http")).
func SlogAccessLog(log *slog.Logger) gin.HandlerFunc {
	if log == nil {
		log = slog.Default()
	}
	return func(c *gin.Context) {
		started := time.Now()
		path := c.Request.URL.Path
		if raw := c.Request.URL.RawQuery; raw != "" {
			path = path + "?" + raw
		}

		c.Next()

		status := c.Writer.Status()
		attrs := []any{
			"method", c.Request.Method,
			"path", path,
			"status", status,
			"size", c.Writer.Size(),
			"durationMs", time.Since(started).Milliseconds(),
			"clientIp", c.ClientIP(),
		}
		if errs := c.Errors.ByType(gin.ErrorTypePrivate).String(); errs != "" {
			attrs = append(attrs, "errors", errs)
		}

		switch {
		case status >= 500:
			log.Error("event=request", attrs...)
		case status >= 400:
			log.Warn("event=request", attrs...)
		default:
			log.Info("event=request", attrs...)
		}
	}
}

// SlogRecovery recovers from panics and reports them via slog (instead of
// gin's default stderr dump). io.Discard is passed to gin so the framework
// does not duplicate the stack trace through its built-in writer.
func SlogRecovery(log *slog.Logger) gin.HandlerFunc {
	if log == nil {
		log = slog.Default()
	}
	return gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, recovered any) {
		log.Error("event=panic",
			"reason", fmt.Sprint(recovered),
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"clientIp", c.ClientIP(),
			"stack", string(debug.Stack()),
		)
		c.AbortWithStatus(http.StatusInternalServerError)
	})
}
