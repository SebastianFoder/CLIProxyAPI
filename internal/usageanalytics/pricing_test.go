package usageanalytics

import (
	"math"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

func TestEstimateUSD(t *testing.T) {
	for _, tc := range []struct {
		name, model                                          string
		input, cached, writes, output, reasoning, longWrites int64
		want                                                 float64
		priced                                               bool
	}{
		{name: "long context snapshot", model: "gpt-5.5-2026-04-23", input: 300_000, cached: 200_000, output: 100_000, reasoning: 90_000, want: 5.7, priced: true},
		{name: "mixed cache TTLs", model: "claude-sonnet-5-5-20261001", input: 500_000, cached: 100_000, writes: 200_000, output: 100_000, longWrites: 100_000, want: 2.06, priced: true},
		{name: "Gemini cache and reasoning", model: "models/gemini-3.1-pro-preview", input: 100_000, cached: 50_000, output: 100_000, reasoning: 90_000, want: 1.31, priced: true},
		{name: "unavailable model", model: "custom-model", input: 500, output: 10},
		{name: "unavailable cache write price", model: "gpt-5.5", input: 500, writes: 300, output: 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			detail := usage.Detail{
				TokenBreakdown:        usage.NewSubsetTokenBreakdown(tc.input, tc.cached, tc.writes, tc.output, tc.reasoning, tc.input+tc.output),
				CacheCreation1hTokens: usage.Int64Ptr(tc.longWrites),
			}
			got, priced := estimateUSD(tc.model, detail, time.Time{})
			if priced != tc.priced || math.Abs(got-tc.want) > 1e-12 {
				t.Fatalf("got $%v priced=%v, want $%v priced=%v", got, priced, tc.want, tc.priced)
			}
		})
	}
}
