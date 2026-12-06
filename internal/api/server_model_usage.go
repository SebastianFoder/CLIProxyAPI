package api

import (
	"bytes"
	_ "embed"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/usageanalytics"
	log "github.com/sirupsen/logrus"
)

//go:embed web/model_usage.html
var modelUsagePage []byte

//go:embed web/model_usage.js
var modelUsageScript []byte

const modelUsageLink = `<a href="/management/usage" style="position:fixed;right:1rem;bottom:1rem;z-index:20;padding:.6rem 1rem;border:1px solid #5c697d;border-radius:.5rem;background:#182233;color:#fff;font:600 14px system-ui,sans-serif;text-decoration:none;box-shadow:0 2px 8px #0003">Model usage</a>`

func (s *Server) captureModelUsage(c *gin.Context) {
	cfg := s.getConfig()
	if cfg != nil && cfg.UsageStatisticsEnabled && !cfg.Home.Enabled && s.modelUsage != nil {
		ctx := usageanalytics.WithStore(c.Request.Context(), s.modelUsage)
		c.Request = c.Request.WithContext(ctx)
	}
	c.Next()
}

func (s *Server) serveManagementPanelWithUsageLink(c *gin.Context, path string) {
	page, errRead := os.ReadFile(path)
	if errRead != nil {
		log.WithError(errRead).Error("read management control panel")
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	index := bytes.LastIndex(page, []byte("</body>"))
	if index < 0 {
		index = len(page)
	}
	linked := make([]byte, 0, len(page)+len(modelUsageLink))
	linked = append(linked, page[:index]...)
	linked = append(linked, modelUsageLink...)
	linked = append(linked, page[index:]...)
	c.Data(http.StatusOK, "text/html; charset=utf-8", linked)
}

func (s *Server) modelUsagePageAvailable(c *gin.Context) bool {
	if !s.managementAvailable(c) {
		return false
	}
	if s.getConfig().RemoteManagement.DisableControlPanel {
		c.AbortWithStatus(http.StatusNotFound)
		return false
	}
	return true
}

func (s *Server) serveModelUsagePage(c *gin.Context) {
	if !s.modelUsagePageAvailable(c) {
		return
	}
	c.Header("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
	c.Data(http.StatusOK, "text/html; charset=utf-8", modelUsagePage)
}

func (s *Server) serveModelUsageScript(c *gin.Context) {
	if s.modelUsagePageAvailable(c) {
		c.Data(http.StatusOK, "text/javascript; charset=utf-8", modelUsageScript)
	}
}

func (s *Server) getModelUsage(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	enabled := s.getConfig().UsageStatisticsEnabled
	rows := []usageanalytics.Row{}
	if s.modelUsage != nil {
		// Avoid creating a database when collection has never been enabled.
		var errRead error
		rows, errRead = s.modelUsage.Rows(enabled)
		if errRead != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Model usage storage is unavailable. Check the server logs."})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"enabled": enabled, "rows": rows})
}
