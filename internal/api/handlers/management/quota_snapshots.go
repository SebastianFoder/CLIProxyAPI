package management

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/codex"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/usageanalytics"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// CanSampleQuota reports whether the credential can be sampled through its OAuth usage endpoint.
func CanSampleQuota(auth *coreauth.Auth) bool {
	if auth == nil || auth.Disabled || auth.Status == coreauth.StatusDisabled || auth.AuthKind() != coreauth.AuthKindOAuth {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(auth.Provider)) {
	case "claude", "codex":
		token, _ := auth.Metadata["access_token"].(string)
		return strings.TrimSpace(token) != "" && auth.EnsureIndex() != ""
	}
	return false
}

// ReadQuotaSnapshot fetches one account-level quota reading using the existing management transport.
func (h *Handler) ReadQuotaSnapshot(ctx context.Context, auth *coreauth.Auth) (usageanalytics.QuotaReading, error) {
	h.mu.Lock()
	client := h.newAPICallClient(auth, "")
	h.mu.Unlock()
	defer client.CloseIdleConnections()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return readQuotaSnapshot(ctx, client, auth, time.Now)
}

func readQuotaSnapshot(ctx context.Context, client *http.Client, auth *coreauth.Auth, now func() time.Time) (usageanalytics.QuotaReading, error) {
	if !CanSampleQuota(auth) {
		return usageanalytics.QuotaReading{}, errors.New("unsupported quota credential")
	}
	provider := strings.ToLower(strings.TrimSpace(auth.Provider))
	url := "https://api.anthropic.com/api/oauth/usage"
	if provider == "codex" {
		url = "https://chatgpt.com/backend-api/wham/usage"
	}
	req, errRequest := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if errRequest != nil {
		return usageanalytics.QuotaReading{}, errRequest
	}
	token, _ := auth.Metadata["access_token"].(string)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	req.Header.Set("Accept", "application/json")
	if provider == "claude" {
		req.Header.Set("User-Agent", "claude-cli/2.1.280 (external, cli)")
		req.Header.Set("Anthropic-Beta", "oauth-2025-04-20")
	} else {
		req.Header.Set("User-Agent", "codex-tui/0.149.1")
		if accountID := quotaCodexAccountID(auth); accountID != "" {
			req.Header.Set("ChatGPT-Account-ID", accountID)
		}
	}
	resp, errDo := client.Do(req)
	if errDo != nil {
		return usageanalytics.QuotaReading{}, errors.New("quota request failed")
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.WithError(errClose).Debug("close quota response body")
		}
	}()
	if resp.StatusCode != http.StatusOK {
		return usageanalytics.QuotaReading{}, fmt.Errorf("quota endpoint returned HTTP %d", resp.StatusCode)
	}
	const maxQuotaResponse = 1 << 20
	raw, errRead := io.ReadAll(io.LimitReader(resp.Body, maxQuotaResponse+1))
	if errRead != nil || len(raw) > maxQuotaResponse || !json.Valid(raw) {
		return usageanalytics.QuotaReading{}, errors.New("invalid quota response")
	}
	at := now()
	sample, hours, ok := parseQuotaSnapshot(provider, ojson.ParseBytes(raw), at)
	if !ok {
		return usageanalytics.QuotaReading{}, errors.New("account quota window unavailable")
	}
	return usageanalytics.QuotaReading{
		AuthIndex: auth.EnsureIndex(), Provider: provider, PeriodHours: hours, Sample: sample,
	}, nil
}

func quotaCodexAccountID(auth *coreauth.Auth) string {
	for _, field := range []string{"chatgpt_account_id", "account_id"} {
		if value, _ := auth.Metadata[field].(string); strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	if idToken, _ := auth.Metadata["id_token"].(string); idToken != "" {
		if claims, errParse := codex.ParseJWTToken(idToken); errParse == nil {
			return strings.TrimSpace(claims.GetAccountID())
		}
	}
	return ""
}

func quotaField(node ojson.Result, names ...string) ojson.Result {
	for _, name := range names {
		if value := node.Get(name); value.Exists() {
			return value
		}
	}
	return ojson.Result{}
}

func parseQuotaSnapshot(provider string, root ojson.Result, at time.Time) (usageanalytics.QuotaSample, float64, bool) {
	sample := usageanalytics.QuotaSample{AtMS: at.UnixMilli()}
	var foundHours float64
	setWindow := func(used ojson.Result, hours float64, reset time.Time) {
		if used.Type != ojson.Number || hours <= foundHours || math.IsNaN(used.Float()) || math.IsInf(used.Float(), 0) {
			return
		}
		foundHours = hours
		sample.Remaining = math.Max(0, math.Min(100, 100-used.Float()))
		sample.ResetAtMS = nil
		if reset.After(at) {
			millis := reset.UnixMilli()
			sample.ResetAtMS = &millis
		}
	}
	if provider == "claude" {
		for _, spec := range []struct {
			key   string
			hours float64
		}{{"seven_day", 168}, {"five_hour", 5}} {
			window := root.Get(spec.key)
			reset, _ := time.Parse(time.RFC3339Nano, window.Get("resets_at").String())
			setWindow(window.Get("utilization"), spec.hours, reset)
		}
		return sample, foundHours, foundHours > 0
	}
	limits := quotaField(root, "rate_limit", "rateLimit")
	for _, spec := range []struct {
		snake string
		camel string
		hours float64
	}{{"primary_window", "primaryWindow", 5}, {"secondary_window", "secondaryWindow", 168}} {
		window := quotaField(limits, spec.snake, spec.camel)
		hours := spec.hours
		if seconds := quotaField(window, "limit_window_seconds", "limitWindowSeconds").Int(); seconds > 0 {
			hours = float64(seconds) / 3600
		}
		var reset time.Time
		if unix := quotaField(window, "reset_at", "resetAt").Int(); unix > 0 {
			reset = time.Unix(unix, 0)
		} else if seconds := quotaField(window, "reset_after_seconds", "resetAfterSeconds").Int(); seconds > 0 && seconds <= 31*24*3600 {
			reset = at.Add(time.Duration(seconds) * time.Second)
		}
		setWindow(quotaField(window, "used_percent", "usedPercent"), hours, reset)
	}
	return sample, foundHours, foundHours > 0
}
