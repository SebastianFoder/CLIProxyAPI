package api

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/usageanalytics"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

type modelUsageObserver func(usage.Record)

func (f modelUsageObserver) HandleUsage(_ context.Context, record usage.Record) {
	f(record)
}

func TestManagementModelUsage(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "test-management-key")
	staticDir := t.TempDir()
	t.Setenv("MANAGEMENT_STATIC_PATH", staticDir)
	if errWrite := os.WriteFile(filepath.Join(staticDir, "management.html"), []byte("<html><body>Panel</body></html>"), 0o600); errWrite != nil {
		t.Fatal(errWrite)
	}
	server := newTestServer(t)
	t.Cleanup(func() {
		if errClose := server.modelUsage.Close(); errClose != nil {
			t.Error(errClose)
		}
	})
	request := func(path, key string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		response := httptest.NewRecorder()
		server.engine.ServeHTTP(response, req)
		if response.Code != want {
			t.Fatalf("%s: got %d, want %d (%s)", path, response.Code, want, response.Body)
		}
		return response
	}
	const modelsPath = "/v8/management/observability/usage/models"
	const quotaHistoryPath = "/v8/management/observability/usage/quota-history"
	const managementKey = "test-management-key"
	request(modelsPath, "", http.StatusUnauthorized)
	request(quotaHistoryPath, "", http.StatusUnauthorized)
	request(quotaHistoryPath, managementKey, http.StatusOK)
	if body := request("/management.html", "", http.StatusOK).Body.String(); !strings.Contains(body, `href="/management/usage"`) {
		t.Fatalf("model usage link missing from panel: %s", body)
	}
	request("/management/usage", "", http.StatusOK)
	request("/management/usage.js", "", http.StatusOK)

	read := func() (bool, []usageanalytics.Row) {
		t.Helper()
		response := request(modelsPath, managementKey, http.StatusOK)
		if response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("management data must not be cached")
		}
		var result struct {
			Enabled bool                 `json:"enabled"`
			Rows    []usageanalytics.Row `json:"rows"`
		}
		if errDecode := json.Unmarshal(response.Body.Bytes(), &result); errDecode != nil {
			t.Fatal(errDecode)
		}
		return result.Enabled, result.Rows
	}
	if enabled, rows := read(); enabled || len(rows) != 0 {
		t.Fatalf("got enabled=%v rows=%+v on empty disabled database", enabled, rows)
	}
	if _, errStat := os.Stat(filepath.Join(server.cfg.AuthDir, "model-usage.db")); !os.IsNotExist(errStat) {
		t.Fatalf("disabled collection created a file: %v", errStat)
	}
	cfg := *server.cfg
	cfg.UsageStatisticsEnabled = true
	server.UpdateClients(&cfg)

	handled := make(chan struct{}, 3)
	usage.RegisterNamedPlugin(t.Name(), modelUsageObserver(func(record usage.Record) {
		if record.RequestID == t.Name() {
			handled <- struct{}{}
		}
	}))
	t.Cleanup(func() { usage.RegisterNamedPlugin(t.Name(), modelUsageObserver(func(usage.Record) {})) })
	server.engine.GET("/test-model-usage/:effort", func(c *gin.Context) {
		ctx, cancel := server.handlers.GetContextWithCancel(nil, c, context.Background())
		defer cancel()
		usage.PublishRecord(ctx, usage.Record{
			RequestID: t.Name(), Provider: "codex", Model: "gpt-alias", ResponseModel: "gpt-6.2-sol",
			ReasoningEffort: c.Param("effort"),
			Detail:          usage.Detail{TokenBreakdown: usage.NewSubsetTokenBreakdown(100, 25, 0, 40, 15, 140)},
		})
		c.Status(http.StatusOK)
	})
	for _, effort := range []string{"high", "low", "high"} {
		request("/test-model-usage/"+effort, "", http.StatusOK)
	}
	deadline := time.After(5 * time.Second)
	for range 3 {
		select {
		case <-handled:
		case <-deadline:
			t.Fatal("usage records did not reach the usage plugins")
		}
	}
	enabled, rows := read()
	if !enabled || len(rows) != 2 {
		t.Fatalf("got enabled=%v rows=%+v", enabled, rows)
	}
	for _, row := range rows {
		count := int64(1)
		if row.Effort == "high" {
			count = 2
		} else if row.Effort != "low" {
			t.Fatalf("unexpected effort: %+v", row)
		}
		if row.Model != "gpt-6.2-sol" || row.Provider != "codex" || row.Requests != count ||
			row.TotalTokens != 140*count || row.CachedInputTokens != 25*count || row.ReasoningTokens != 15*count ||
			row.PricedRequests != count || math.Abs(row.EstimatedUSD-float64(count)*0.0005525) > 1e-12 {
			t.Fatalf("unexpected row: %+v", row)
		}
	}
	if errClose := server.modelUsage.Close(); errClose != nil {
		t.Fatal(errClose)
	}
	server.modelUsage = usageanalytics.NewStore(cfg.AuthDir)
	cfg.UsageStatisticsEnabled = false
	server.UpdateClients(&cfg)
	if enabled, rows = read(); enabled || len(rows) != 2 {
		t.Fatalf("reopened database: enabled=%v rows=%+v", enabled, rows)
	}
}
