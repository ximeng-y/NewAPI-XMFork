package middleware

import (
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// RequestArchiveCollector installs the per-request collector of upstream error
// responses for the failed-request archive. It does nothing unless
// REQUEST_ARCHIVE_ENABLED is set.
func RequestArchiveCollector() gin.HandlerFunc {
	return func(c *gin.Context) {
		service.AttachRequestArchiveCollector(c)
		c.Next()
	}
}
