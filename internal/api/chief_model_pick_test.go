package api

import (
	"strings"
	"testing"
)

// pickCatalog is a catalogue shaped like OpenRouter's own: a model next to its
// dated, -pro and :batch variants. muster's copy is sorted by id
// (fetchOpenRouterCatalog), where "-" sorts before "." (deepseek-v4-flash-*
// before deepseek-v4.1-flash); rankCatalog must not lean on the order it is
// given, so here the variants come FIRST and the order alone would put the
// wrong one on top.
var pickCatalog = []CatalogModel{
	{ID: "deepseek/deepseek-v4.1-flash-1017", Name: "DeepSeek: DeepSeek V4.1 Flash 1017"},
	{ID: "deepseek/deepseek-v4.1-flash:batch", Name: "DeepSeek: DeepSeek V4.1 Flash (batch)"},
	{ID: "openai/gpt-6-luna-pro", Name: "OpenAI: GPT-6 Luna Pro"},
	{ID: "deepseek/deepseek-v4.1-flash", Name: "DeepSeek: DeepSeek V4.1 Flash"},
	{ID: "openai/gpt-6-luna", Name: "OpenAI: GPT-6 Luna"},
	{ID: "openai/gpt-5.6-luna-mini", Name: "OpenAI: GPT-5.6 Luna Mini"},
	{ID: "qwen/qwen3-coder", Name: "Qwen: Qwen3 Coder"},
}

// TestThePickerSearchIsFuzzy: the New session picker's search (rankCatalog;
// an operator asked that a model be found without typing its exact name) finds a
// model by an abbreviation of its id, by its words with other separators and
// in any order, and lists the CLOSEST model first — the shortest id of its
// tier — rather than whichever variant the catalogue happens to list first.
//
// RED at main: "gpt 6 luna" and "luna gpt" found nothing (a several-word query
// matched only letter for letter, spaces included, and no id holds a space),
// and every other case listed a variant first (ties kept the catalogue's
// order).
func TestThePickerSearchIsFuzzy(t *testing.T) {
	cases := []struct{ q, want string }{
		{"dsflash", "deepseek/deepseek-v4.1-flash deepseek/deepseek-v4.1-flash-1017 deepseek/deepseek-v4.1-flash:batch"},
		{"deepseek 4.1 flash", "deepseek/deepseek-v4.1-flash deepseek/deepseek-v4.1-flash-1017 deepseek/deepseek-v4.1-flash:batch"},
		{"luna", "openai/gpt-6-luna openai/gpt-6-luna-pro openai/gpt-5.6-luna-mini"},
		{"gpt 6 luna", "openai/gpt-6-luna openai/gpt-6-luna-pro openai/gpt-5.6-luna-mini"}, // 6 is in 5.6 too
		{"luna gpt", "openai/gpt-6-luna openai/gpt-6-luna-pro openai/gpt-5.6-luna-mini"},
		// A word in no model: nothing, not the models the other words match.
		{"luna 7", ""},
	}
	for _, c := range cases {
		var got []string
		for _, m := range rankCatalog(c.q, pickCatalog, 3) {
			got = append(got, m.ID)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("search %q:\n  got  %v\n  want %s", c.q, got, c.want)
		}
	}
}
