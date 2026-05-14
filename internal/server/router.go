package server

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"hookhub/internal/webhook"
)

// NewEngine assembles the gin.Engine with middleware, two health endpoints
// and the registered webhook sources. Each source is mounted at
// "/webhook/<Source.Name()>". Tests can drive the engine through
// engine.ServeHTTP without spinning up a real listener.
//
// If log is nil, slog.Default() is used for the access log and recovery
// middlewares.
func NewEngine(sources []webhook.Source, log *slog.Logger) *gin.Engine {
	if log == nil {
		log = slog.Default()
	}

	r := gin.New()
	r.Use(SlogAccessLog(log.With("tag", "http")))
	r.Use(SlogRecovery(log.With("tag", "http")))

	r.GET("/", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"message": "Hello, World!"})
	})
	r.GET("/ping", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"message": "pong"})
	})

	for _, s := range sources {
		r.Handle(s.Method(), "/webhook/"+s.Name(), s.Handle)
	}

	return r
}
