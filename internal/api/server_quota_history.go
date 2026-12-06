package api

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/api/handlers/management"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/usageanalytics"
	log "github.com/sirupsen/logrus"
)

func (s *Server) quotaHistoryEnabled() bool {
	cfg := s.getConfig()
	return cfg != nil && cfg.UsageStatisticsEnabled && !cfg.Home.Enabled &&
		s.managementRoutesEnabled.Load() && s.modelUsage != nil
}

func (s *Server) runQuotaSampler(ctx context.Context) {
	ticker := time.NewTicker(usageanalytics.QuotaSnapshotInterval)
	defer ticker.Stop()
	for {
		s.sampleQuota(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) sampleQuota(ctx context.Context) {
	if !s.quotaHistoryEnabled() || s.handlers == nil || s.handlers.AuthManager == nil || s.mgmt == nil {
		return
	}
	var readings []usageanalytics.QuotaReading
	attempted := 0
	for _, auth := range s.handlers.AuthManager.List() {
		if ctx.Err() != nil || !s.quotaHistoryEnabled() {
			return
		}
		if !management.CanSampleQuota(auth) {
			continue
		}
		attempted++
		reading, errRead := s.mgmt.ReadQuotaSnapshot(ctx, auth)
		if errRead != nil {
			log.WithField("provider", auth.Provider).WithError(errRead).Debug("quota snapshot unavailable")
			continue
		}
		latest, okLatest := s.handlers.AuthManager.GetByID(auth.ID)
		if okLatest && latest.RegistrationEpoch == auth.RegistrationEpoch && management.CanSampleQuota(latest) {
			readings = append(readings, reading)
		}
	}
	if ctx.Err() != nil || !s.quotaHistoryEnabled() || attempted == 0 {
		return
	}
	if errSave := s.modelUsage.SaveQuotaReadings(time.Now(), readings); errSave != nil {
		log.WithError(errSave).Warn("save quota snapshots")
		return
	}
	log.WithFields(log.Fields{"attempted": attempted, "recorded": len(readings)}).Debug("quota snapshot run complete")
}

func (s *Server) getQuotaHistory(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	enabled := s.quotaHistoryEnabled()
	history := make(map[string]usageanalytics.QuotaSeries)
	tracked := make([]string, 0)
	if enabled {
		var errRead error
		history, errRead = s.modelUsage.QuotaHistory(time.Now())
		if errRead != nil {
			log.WithError(errRead).Warn("read quota snapshots")
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "quota history is unavailable"})
			return
		}
		if s.handlers != nil && s.handlers.AuthManager != nil {
			for _, auth := range s.handlers.AuthManager.List() {
				if management.CanSampleQuota(auth) {
					tracked = append(tracked, auth.EnsureIndex())
				}
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"enabled": enabled, "history": history, "tracked": tracked})
}
