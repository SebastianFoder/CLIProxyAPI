package management

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

type quotaTestTransport func(*http.Request) (*http.Response, error)

func (transport quotaTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestReadQuotaSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		provider, host, path, body string
		hours, remaining           float64
		reset                      time.Duration
	}{
		{
			provider: "claude", host: "api.anthropic.com", path: "/api/oauth/usage",
			body:  `{"five_hour":{"utilization":42},"seven_day":{"utilization":0,"resets_at":null},"seven_day_opus":{"utilization":99}}`,
			hours: 168, remaining: 100,
		},
		{
			provider: "codex", host: "chatgpt.com", path: "/backend-api/wham/usage",
			body:  `{"rateLimit":{"primaryWindow":{"limitWindowSeconds":604800,"usedPercent":73.5,"resetAfterSeconds":3600},"secondaryWindow":{"limitWindowSeconds":18000,"usedPercent":12}}}`,
			hours: 168, remaining: 26.5, reset: time.Hour,
		},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			transport := quotaTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Host != tc.host || req.URL.Path != tc.path {
					t.Fatalf("unexpected quota request method or endpoint")
				}
				if req.Header.Get("Authorization") != "Bearer fixture-token" {
					t.Fatal("expected OAuth authorization header")
				}
				if tc.provider == "codex" && req.Header.Get("ChatGPT-Account-ID") != "fixture-account" {
					t.Fatal("expected Codex account identifier")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			auth := &coreauth.Auth{
				ID: "fixture-auth", Provider: tc.provider, Index: "fixture-index",
				Metadata: map[string]any{"access_token": "fixture-token", "account_id": "fixture-account"},
			}
			reading, errRead := readQuotaSnapshot(context.Background(), &http.Client{Transport: transport}, auth, func() time.Time { return now })
			if errRead != nil {
				t.Fatal(errRead)
			}
			if reading.AuthIndex != "fixture-index" || reading.Provider != tc.provider ||
				reading.Sample.AtMS != now.UnixMilli() || reading.PeriodHours != tc.hours || reading.Sample.Remaining != tc.remaining {
				t.Fatalf("unexpected reading: %+v", reading)
			}
			if tc.reset == 0 && reading.Sample.ResetAtMS != nil {
				t.Fatalf("expected no scheduled reset: %+v", reading.Sample)
			}
			if tc.reset > 0 && (reading.Sample.ResetAtMS == nil || *reading.Sample.ResetAtMS != now.Add(tc.reset).UnixMilli()) {
				t.Fatalf("unexpected scheduled reset: %+v", reading.Sample)
			}
		})
	}
}

func TestReadQuotaSnapshotSkipsDisabledAndAPIKeyAuth(t *testing.T) {
	for _, auth := range []*coreauth.Auth{
		{ID: "api-key", Provider: "claude", Attributes: map[string]string{"api_key": "test-key"}, Metadata: map[string]any{"access_token": "test"}},
		{ID: "disabled", Provider: "codex", Disabled: true, Metadata: map[string]any{"access_token": "test"}},
		{ID: "unsupported", Provider: "other", Metadata: map[string]any{"access_token": "test"}},
	} {
		transport := quotaTestTransport(func(*http.Request) (*http.Response, error) {
			t.Error("ineligible quota credential made an upstream request")
			return nil, errors.New("unexpected request")
		})
		if _, errRead := readQuotaSnapshot(context.Background(), &http.Client{Transport: transport}, auth, time.Now); errRead == nil {
			t.Fatalf("expected %s to be skipped", auth.ID)
		}
	}
}
