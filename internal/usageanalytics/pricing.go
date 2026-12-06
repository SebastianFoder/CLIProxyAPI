package usageanalytics

import (
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

// Prices are standard API USD per million tokens.
type tokenRates struct {
	input, output, cached float64
	shortWrite, longWrite float64
}

type modelRates struct {
	standard         tokenRates
	longContext      tokenRates
	contextThreshold int64
}

// https://developers.openai.com/api/docs/pricing
// https://platform.claude.com/docs/en/about-claude/pricing
// https://ai.google.dev/gemini-api/docs/pricing
var models = map[string]modelRates{
	"gpt-6.2-astra":      openAIRates(8, 40, 0.4, 16, 60, 0.8, true),
	"gpt-6.2-sol":        openAIRates(2, 10, 0.10, 4, 15, 0.20, true),
	"gpt-6-astra":        openAIRates(10, 50, 1, 20, 75, 2, true),
	"gpt-6.1-sol":        openAIRates(2, 10, 0.10, 4, 15, 0.20, true),
	"gpt-6.1-terra":      openAIRates(1, 5, 0.05, 2, 7.5, 0.10, true),
	"gpt-6-sol":          openAIRates(2, 10, 0.20, 4, 15, 0.40, true),
	"gpt-6-luna":         openAIRates(0.10, 0.50, 0.01, 0.20, 0.75, 0.02, true),
	"gpt-5.6-sol":        openAIRates(5, 30, 0.50, 10, 45, 1, true),
	"gpt-5.6-terra":      openAIRates(2, 12, 0.20, 4, 18, 0.40, true),
	"gpt-5.6-luna":       openAIRates(0.20, 1.20, 0.02, 0.40, 1.80, 0.04, true),
	"gpt-5.5":            openAIRates(5, 30, 0.50, 10, 45, 1, false),
	"gpt-5.5-pro":        openAIRates(30, 180, 0, 60, 270, 0, false),
	"gpt-5.4":            openAIRates(2.50, 15, 0.25, 5, 22.50, 0.50, false),
	"gpt-5.4-pro":        openAIRates(30, 180, 0, 60, 270, 0, false),
	"gpt-5.4-mini":       standardRates(0.75, 4.50, 0.075),
	"gpt-5.4-nano":       standardRates(0.20, 1.25, 0.02),
	"gpt-5.3-codex":      standardRates(1.75, 14, 0.175),
	"gpt-5.2-codex":      standardRates(1.75, 14, 0.175),
	"gpt-5.2":            standardRates(1.75, 14, 0.175),
	"gpt-5.1-codex-max":  standardRates(1.25, 10, 0.125),
	"gpt-5.1-codex":      standardRates(1.25, 10, 0.125),
	"gpt-5.1-codex-mini": standardRates(0.25, 2, 0.025),
	"gpt-5-codex":        standardRates(1.25, 10, 0.125),
	"claude-opus-5.5":    claudeRates(4, 20, 0.20),
	"claude-opus-5":      claudeRates(5, 25, 0.50),
	"claude-opus-4.8":    claudeRates(5, 25, 0.50),
	"claude-opus-4.7":    claudeRates(5, 25, 0.50),
	"claude-opus-4.6":    claudeRates(5, 25, 0.50),
	"claude-opus-4.5":    claudeRates(5, 25, 0.50),
	"claude-sonnet-5.5":  claudeRates(2, 10, 0.10),
	"claude-sonnet-5":    claudeRates(2, 10, 0.20),
	"claude-sonnet-4.6":  claudeRates(3, 15, 0.30),
	"claude-sonnet-4.5":  claudeRates(3, 15, 0.30),
	"claude-haiku-4.5":   claudeRates(1, 5, 0.10),
	"claude-haiku-5.5": {
		standard:         claudeRates(0.10, 0.50, 0.01).standard,
		longContext:      claudeRates(0.50, 2.50, 0.05).standard,
		contextThreshold: 100_000,
	},
	"gemini-4-carbon":        standardRates(4, 20, 0.20),
	"gemini-4-neon":          standardRates(3, 15, 0.15),
	"gemini-4-hydrogen":      standardRates(1.50, 7.50, 0.075),
	"gemini-3.5-flash-lite":  standardRates(0.30, 2.50, 0.03),
	"gemini-3.1-flash-lite":  standardRates(0.25, 1.50, 0.025),
	"gemini-3-flash-preview": standardRates(0.50, 3, 0.05),
	"gemini-2.5-flash-lite":  standardRates(0.10, 0.40, 0.01),
	"gemini-3.1-pro-preview": {
		standard:         tokenRates{input: 2, output: 12, cached: 0.20},
		longContext:      tokenRates{input: 4, output: 18, cached: 0.40},
		contextThreshold: 200_000,
	},
}

func standardRates(input, output, cached float64) modelRates {
	return modelRates{standard: tokenRates{input: input, output: output, cached: cached}}
}

func claudeRates(input, output, cached float64) modelRates {
	return modelRates{standard: tokenRates{input: input, output: output, cached: cached, shortWrite: input * 1.25, longWrite: input * 2}}
}

func openAIRates(input, output, cached, longInput, longOutput, longCached float64, cacheWrites bool) modelRates {
	rates := modelRates{
		standard:         tokenRates{input: input, output: output, cached: cached},
		longContext:      tokenRates{input: longInput, output: longOutput, cached: longCached},
		contextThreshold: 272_000,
	}
	if cacheWrites {
		rates.standard.shortWrite = input * 1.25
		rates.standard.longWrite = input * 2.5
		rates.longContext.shortWrite = longInput * 1.25
		rates.longContext.longWrite = longInput * 2.5
	}
	return rates
}

func normalizePriceModel(model string) string {
	model = strings.TrimPrefix(strings.ToLower(model), "models/")
	if len(model) > 11 && model[len(model)-11] == '-' {
		if _, errDate := time.Parse("2006-01-02", model[len(model)-10:]); errDate == nil {
			model = model[:len(model)-11]
		}
	}
	if strings.HasPrefix(model, "claude-") {
		if len(model) > 9 && model[len(model)-9] == '-' {
			if _, errDate := time.Parse("20060102", model[len(model)-8:]); errDate == nil {
				model = model[:len(model)-9]
			}
		}
		parts := strings.Split(model, "-")
		if len(parts) == 4 && len(parts[2]) == 1 && len(parts[3]) == 1 {
			model = strings.Join(parts[:3], "-") + "." + parts[3]
		}
	}
	return model
}

var geminiFlashStandardFrom = time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)

func estimateUSD(model string, detail usage.Detail, at time.Time) (float64, bool) {
	tokens := detail.TokenBreakdown
	if tokens.TotalTokens == 0 || tokens.Quality != usage.TokenAccountingQualityComplete ||
		positive(detail.AudioInputTokens) || positive(detail.AudioOutputTokens) ||
		positive(detail.ImageOutputTokens) || positive(detail.ImageCount) || positive(detail.VideoInputTokens) {
		return 0, false
	}
	model = normalizePriceModel(model)
	rates, known := models[model]
	if model == "gemini-3.8-flash" || model == "gemini-3.6-flash" {
		rates, known = standardRates(0.75, 3.75, 0.075), true
		if !at.Before(geminiFlashStandardFrom) {
			rates = standardRates(1.50, 7.50, 0.15)
		}
	}
	if !known {
		return 0, false
	}
	price := rates.standard
	input := tokens.Input
	if rates.contextThreshold > 0 && input.TotalTokens > rates.contextThreshold {
		price = rates.longContext
	}
	longWrites := tokenValue(detail.CacheCreation1hTokens) + tokenValue(detail.CacheCreation12hTokens)
	if (input.CacheReadTokens > 0 && price.cached == 0) ||
		(input.CacheWriteTokens > 0 && price.shortWrite == 0) ||
		longWrites > input.CacheWriteTokens {
		return 0, false
	}
	cost := float64(input.UncachedTokens)*price.input + float64(input.CacheReadTokens)*price.cached +
		float64(input.CacheWriteTokens-longWrites)*price.shortWrite + float64(longWrites)*price.longWrite +
		float64(tokens.Output.TotalTokens)*price.output
	return cost / 1_000_000, true
}

func tokenValue(tokens *int64) int64 {
	if tokens == nil {
		return 0
	}
	return max(0, *tokens)
}

func positive(tokens *int64) bool {
	return tokenValue(tokens) > 0
}
