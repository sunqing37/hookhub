// Package webhook defines the plug-in contract for inbound webhook sources.
// Each source lives in its own subpackage (e.g. webhook/bugly) and is wired
// into the HTTP router via server.NewEngine.
//
// Adding a new source is purely additive:
//  1. Create internal/webhook/<name>/source.go implementing Source.
//  2. Wire it up in main.go: sources = append(sources, foo.NewSource(...))
//
// No changes to webhook/, server/, or main.go's plumbing are required.
package webhook

import "github.com/gin-gonic/gin"

// Source is a single inbound webhook endpoint (Bugly crashes, GitHub
// notifications, Sentry alerts, …).
//
// The router exposes each Source at "/webhook/<Name()>"; implementations
// must not assume any specific path is reserved beyond their own.
//
// Implementations should be safe for concurrent use.
type Source interface {
	// Name returns the short identifier used for routing and logging.
	// Convention: lowercase, no slashes (e.g. "bugly", "github").
	Name() string

	// Method returns the HTTP method the source listens on. Usually "POST".
	Method() string

	// Handle processes one webhook request.
	Handle(c *gin.Context)
}
