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

// TestThePickerSearchIsFuzzy: the New session picker's search (rankCatalog,
// the operator's "it needs to fuzzy match against available models so I can
// more easily search without needing to exactly type the right name") finds a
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

// TestTheEmptyFieldListsRecentAndTheSuggestionsOnce: with nothing typed the
// picker lists the recent models AND the suggested ones
// (MUSTER_CHIEF_DISPATCH_MODELS) — an operator ask: "show me my recently used
// models in addition to the hard coded suggestions" — the recent first, at most
// chiefRecentModelsMax, then each suggestion not already listed, once; a model
// not in the catalogue is in neither.
//
// RED at main: the empty field answered the recent models alone, so a
// suggestion was never listed (shortlistModels did not exist; the pg test
// TestTheEmptyFieldListsTheChiefsRecentModels pins the recent half's order).
func TestTheEmptyFieldListsRecentAndTheSuggestionsOnce(t *testing.T) {
	ids := func(hs []chiefSessionModelHit) string {
		var out []string
		for _, h := range hs {
			out = append(out, h.ID)
		}
		return strings.Join(out, " ")
	}
	recentIDs := []string{"openrouter/qwen/qwen3-coder", "openrouter/vendor-gone/model-gone", "openrouter/openai/gpt-6-luna"}
	suggested := []string{"deepseek/deepseek-v4.1-flash", "openai/gpt-6-luna", "vendor-gone/model-gone-too", "deepseek/deepseek-v4.1-flash"}
	r, s := shortlistModels(recentIDs, suggested, pickCatalog)
	if got, want := ids(r), "openrouter/qwen/qwen3-coder openrouter/openai/gpt-6-luna"; got != want {
		t.Errorf("recent: %q, want %q", got, want)
	}
	// gpt-6-luna is recent, so it is listed there and not again; the
	// suggestion named twice is listed once; the one not in the catalogue not
	// at all.
	if got, want := ids(s), "openrouter/deepseek/deepseek-v4.1-flash"; got != want {
		t.Errorf("suggested: %q, want %q", got, want)
	}
	if len(s) == 1 && s[0].Name != "DeepSeek: DeepSeek V4.1 Flash" {
		t.Errorf("a suggestion is not drawn with its catalogue name: %+v", s[0])
	}

	// No recent model: the suggestions alone, in their configured order.
	r, s = shortlistModels(nil, []string{"openai/gpt-6-luna", "deepseek/deepseek-v4.1-flash"}, pickCatalog)
	if len(r) != 0 || ids(s) != "openrouter/openai/gpt-6-luna openrouter/deepseek/deepseek-v4.1-flash" {
		t.Errorf("no recent model: recent %q, suggested %q", ids(r), ids(s))
	}

	// The recent cap is the recent list's: a suggestion is listed beside a full
	// recent list.
	many := make([]CatalogModel, 0, chiefRecentModelsMax+2)
	var manyIDs []string
	for i := 0; i < chiefRecentModelsMax+1; i++ {
		id := "vendor-r/model-r" + string(rune('a'+i))
		many = append(many, CatalogModel{ID: id})
		manyIDs = append(manyIDs, "openrouter/"+id)
	}
	many = append(many, CatalogModel{ID: "vendor-s/model-s"})
	r, s = shortlistModels(manyIDs, []string{"vendor-s/model-s"}, many)
	if len(r) != chiefRecentModelsMax || ids(s) != "openrouter/vendor-s/model-s" {
		t.Errorf("a full recent list: %d recent (want %d), suggested %q", len(r), chiefRecentModelsMax, ids(s))
	}
}
