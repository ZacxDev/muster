// Package openaiprice is what muster knows of the OpenAI models a container's Codex may
// run on, and what each costs. OpenAI's API reports tokens, not dollars, so muster's
// budget for them is these prices times those tokens.
//
// 🔴 A MODEL THAT IS NOT IN THE TABLE HAS NO PRICE, SO IT IS NEVER RUN: it is not
// offered, no chat is opened on it, and the LLM proxy refuses it (Lookup's ok).
//
// ⚠ THE TABLE IS A COPY of OpenAI's published standard rates
// (developers.openai.com/api/docs/pricing). A price OpenAI changes is wrong here until a
// release of muster corrects it, and regional processing (+10%) is not in it: the limit
// on the key's own OpenAI project is the backstop (docs/codex-containers.md).
package openaiprice

import "strings"

// Rates are USD per million tokens.
type Rates struct {
	// Input is a token read afresh, Cached one read from the prompt cache, CacheWrite
	// one written to it for 30 minutes (the only retention muster lets a request ask
	// for), Output one written, reasoning included.
	Input, Cached, CacheWrite, Output float64
}

// Model is one model.
type Model struct {
	// ID is what the API is asked for; Name what a person is shown.
	ID, Name string
	// Short are its rates for a request of at most LongContextTokens input tokens.
	Short Rates
}

const (
	// LongContextTokens is the input size above which the WHOLE request costs more:
	// input and cache rates double, output is one and a half times.
	LongContextTokens = 272_000
	// MaxInputTokens is the most input the API takes for any model here.
	MaxInputTokens = 922_000
	// MaxOutputTokens is the most output one request can write.
	MaxOutputTokens = 128_000
	// MaxImageTokens is the most one image can cost: 30,000 patches, above which the
	// API refuses it, at 1.2 tokens a patch.
	MaxImageTokens = 36_000
)

// DefaultModel is the one a picker starts on.
const DefaultModel = "gpt-6.2-sol"

// Models are the ones offered, in the order a picker shows them.
var Models = []Model{
	{"gpt-6.2-sol", "GPT-6.2 Sol", Rates{2, 0.10, 2.50, 10}},
	{"gpt-6.3-astra", "GPT-6.3 Astra", Rates{8, 0.40, 10, 40}},
	{"gpt-6.1-terra", "GPT-6.1 Terra", Rates{1, 0.05, 1.25, 5}},
	{"gpt-6-luna", "GPT-6 Luna", Rates{0.10, 0.01, 0.125, 0.50}},
	// Older ones: a chat keeps the model it was opened on.
	{"gpt-6.2-astra", "GPT-6.2 Astra", Rates{8, 0.40, 10, 40}},
	{"gpt-6.1-sol", "GPT-6.1 Sol", Rates{2, 0.10, 2.50, 10}},
	{"gpt-6-astra", "GPT-6 Astra", Rates{10, 1, 12.50, 50}},
	{"gpt-6-sol", "GPT-6 Sol", Rates{2, 0.20, 2.50, 10}},
}

// Lookup is the model with this exact id.
func Lookup(id string) (Model, bool) {
	for _, m := range Models {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}

// Served is the model a response says served it: id itself, or a dated snapshot of it
// ("gpt-6.2-sol-2026-11-02").
func Served(id string) (Model, bool) {
	if m, ok := Lookup(id); ok {
		return m, true
	}
	const date = "-2006-01-02"
	if len(id) > len(date) {
		base, tail := id[:len(id)-len(date)], id[len(id)-len(date):]
		if strings.Trim(tail, "-0123456789") == "" && strings.Count(tail, "-") == 3 && tail[0] == '-' {
			return Lookup(base)
		}
	}
	return Model{}, false
}

// RatesFor are m's rates for a request of input tokens.
func (m Model) RatesFor(input int64) Rates {
	if input <= LongContextTokens {
		return m.Short
	}
	return Rates{m.Short.Input * 2, m.Short.Cached * 2, m.Short.CacheWrite * 2, m.Short.Output * 1.5}
}

// Tokens is a response's usage. Input counts every input token, Cached and CacheWrite
// included, as the API reports it.
type Tokens struct{ Input, Cached, CacheWrite, Output int64 }

// USD is what t costs on m.
func (m Model) USD(t Tokens) float64 {
	r := m.RatesFor(t.Input)
	fresh := max(t.Input-t.Cached-t.CacheWrite, 0)
	return (float64(fresh)*r.Input + float64(t.Cached)*r.Cached + float64(t.CacheWrite)*r.CacheWrite + float64(t.Output)*r.Output) / 1e6
}

// MostInputUSD is the most a request of at most input tokens can cost to read, and
// MostOutputUSD what one token of its answer can: every token written to the cache, at the
// long rates once it may be over the line.
func (m Model) MostInputUSD(input int64) float64 {
	return float64(input) * m.RatesFor(input).CacheWrite / 1e6
}

// MostOutputUSD: see MostInputUSD.
func (m Model) MostOutputUSD(input int64) float64 { return m.RatesFor(input).Output / 1e6 }
