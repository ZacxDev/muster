package openaireq

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// send is what muster would send for body, or why it would not.
func send(t *testing.T, body string) (map[string]any, string) {
	t.Helper()
	req, why := Read([]byte(body))
	if why != "" {
		return nil, why
	}
	b, err := req.Encode("gpt-6.2-sol", 2048)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out, ""
}

func decode(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("%v in %s", err, s)
	}
	return v
}

// hosted are the documented kinds of tool OpenAI runs, or that muster has no reason to send.
var hosted = []string{"file_search", "computer", "computer_use_preview", "web_search", "web_search_2025_08_26", "web_search_preview",
	"web_search_preview_2025_03_11", "mcp", "code_interpreter", "clock", "programmatic_tool_calling", "image_generation", "shell",
	"apply_patch", "video_read", "a_kind_of_tomorrow"}

// documentedItems is every kind of input item in OpenAI's published API description
// (InputItem), and what muster sends of one that has every documented field: "" is a refusal.
var documentedItems = []struct{ kind, given, sent string }{
	{"message", `"role":"user","content":"x","phase":"commentary","status":"completed"`, `"id":"it_1","role":"user","content":"x","phase":"commentary","status":"completed"`},
	{"reasoning", `"summary":[{"type":"summary_text","text":"s"}],"content":[{"type":"reasoning_text","text":"r"}],"encrypted_content":"e","status":"completed"`,
		`"id":"it_1","summary":[{"type":"summary_text","text":"s"}],"content":[{"type":"reasoning_text","text":"r"}],"encrypted_content":"e","status":"completed"`},
	{"function_call", `"call_id":"c","name":"n","namespace":"m","arguments":"{}","status":"completed","async":true,"caller":{"type":"program","caller_id":"p"}`,
		`"call_id":"c","name":"n","namespace":"m","arguments":"{}","status":"completed"`},
	{"function_call_output", `"call_id":"c","name":"n","namespace":"m","output":"o","status":"completed","caller":{"type":"program","caller_id":"p"}`,
		`"call_id":"c","name":"n","namespace":"m","output":"o","status":"completed"`},
	{"custom_tool_call", `"call_id":"c","name":"n","namespace":"m","input":"i","async":true,"caller":{"type":"direct"}`, `"call_id":"c","name":"n","namespace":"m","input":"i"`},
	{"custom_tool_call_output", `"call_id":"c","output":"o","caller":{"type":"direct"}`, `"call_id":"c","output":"o"`},
	{"tool_search_call", `"call_id":"c","execution":"client","arguments":{"query":"q"},"status":"completed"`,
		`"call_id":"c","execution":"client","arguments":{"query":"q"},"status":"completed"`},
	{"tool_search_output", `"call_id":"c","execution":"client","tools":[{"type":"function","name":"f"}],"status":"completed"`,
		`"call_id":"c","execution":"client","tools":[{"type":"function","name":"f"}],"status":"completed"`},
	{"additional_tools", `"role":"developer","tools":[{"type":"function","name":"f"}]`, `"role":"developer","tools":[{"type":"function","name":"f"}]`},
	{"configuration_update", `"reasoning":{"effort":"high","mode":"pro","experimental":{"persistent":true}},"text":{"format":{"type":"text"}}`, `"reasoning":{"effort":"high"}`},
	{"file_search_call", `"queries":["q"],"results":[],"status":"completed"`, ""},
	{"computer_call", `"call_id":"c","action":{"type":"screenshot"},"actions":[],"pending_safety_checks":[],"status":"completed"`, ""},
	{"computer_call_output", `"call_id":"c","output":{"type":"computer_screenshot","image_url":"data:,"}`, ""},
	{"web_search_call", `"action":{"type":"search","query":"q"},"status":"completed"`, ""},
	{"reasoning_deadline", `"deadline":"d","reason":"turn_start"`, ""},
	{"current_time_reminder", `"current_time":"t"`, ""},
	{"clock_call", `"call_id":"c"`, ""},
	{"clock_call_output", `"call_id":"c","output":"o"`, ""},
	{"compaction", `"encrypted_content":"e"`, ""},
	{"compaction_trigger", `"status":null`, ""},
	{"image_generation_call", `"result":"AAAA","status":"completed"`, ""},
	{"code_interpreter_call", `"code":"1","container_id":"c","outputs":[],"status":"completed"`, ""},
	{"shell_call", `"call_id":"c","action":{"commands":["ls"]},"environment":{"type":"container_auto"}`, ""},
	{"shell_call_output", `"call_id":"c","output":[]`, ""},
	{"apply_patch_call", `"call_id":"c","operation":{"type":"delete_file","path":"p"},"status":"completed"`, ""},
	{"apply_patch_call_output", `"call_id":"c","output":"o","status":"completed"`, ""},
	{"mcp_list_tools", `"server_label":"s","tools":[]`, ""},
	{"mcp_approval_request", `"server_label":"s","name":"n","arguments":"{}"`, ""},
	{"mcp_approval_response", `"approval_request_id":"a","approve":true`, ""},
	{"mcp_call", `"server_label":"s","name":"n","arguments":"{}","output":"o"`, ""},
	{"item_reference", `"status":null`, ""},
	{"program", `"call_id":"c","code":"1","fingerprint":"f"`, ""},
	{"program_output", `"call_id":"c","result":"r","status":"completed"`, ""},
	{"an_item_of_tomorrow", `"text":"x"`, ""},
}

// 🔴 EVERY KIND OF ITEM SENDS THE FIELDS IT NAMES AND NOTHING ELSE. Each is given its
// documented fields, an id, a field nobody documented, and OpenAI's own tools under every
// name they are known by.
func TestAnInputItemSendsOnlyWhatIsNamed(t *testing.T) {
	const extra = `,"id":"it_1","a_field_of_tomorrow":{"type":"web_search"},"tools_of_tomorrow":[{"type":"web_search"}],"environment":{"type":"container_auto"},` +
		`"server_url":"https://example.com","file_url":"https://example.com/f","file_id":"file-1"`
	for _, d := range documentedItems {
		out, why := send(t, `{"stream":true,"input":[{"type":"`+d.kind+`",`+d.given+extra+`}]}`)
		if d.sent == "" {
			if !strings.Contains(why, "is not served") {
				t.Errorf("%s: sent %v (%s)", d.kind, out["input"], why)
			}
			continue
		}
		if want := decode(t, `[{"type":"`+d.kind+`",`+d.sent+`}]`); !reflect.DeepEqual(out["input"], want) {
			t.Errorf("%s: sent %v (%s), want %v", d.kind, out["input"], why, want)
		}
	}
	// Its short form, as a person's own message is often written.
	if out, why := send(t, `{"stream":true,"input":[{"role":"user","content":"x"}]}`); !reflect.DeepEqual(out["input"], decode(t, `[{"type":"message","role":"user","content":"x"}]`)) {
		t.Errorf("sent %v (%s)", out["input"], why)
	}
	// Empty content is none.
	for _, c := range []string{`""`, `" "`, `[]`, `[{"type":"input_text","text":""}]`} {
		if out, why := send(t, `{"stream":true,"input":[{"type":"message","role":"user","id":"msg_1","content":`+c+`},{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":""}]}`); !reflect.DeepEqual(out["input"],
			decode(t, `[{"type":"message","role":"user","content":`+c+`},{"type":"reasoning","summary":[],"encrypted_content":""}]`)) {
			t.Errorf("content %s: sent %v (%s)", c, out["input"], why)
		}
	}
	// An id without the content asks for what OpenAI has stored.
	if out, why := send(t, `{"stream":true,"input":[{"type":"message","role":"user","id":"msg_1"},{"type":"reasoning","id":"rs_1","summary":[]}]}`); !reflect.DeepEqual(out["input"],
		decode(t, `[{"type":"message","role":"user"},{"type":"reasoning","summary":[]}]`)) {
		t.Errorf("sent %v (%s)", out["input"], why)
	}
}

// 🔴 NO TOOL OF OPENAI'S IS DEFINED FROM ANY PLACE.
func TestNoToolOfOpenAIsIsSentFromAnyPlace(t *testing.T) {
	places := map[string]string{
		"tools":                         `"input":"x","tools":[%]`,
		"a group of tools":              `"input":"x","tools":[{"type":"namespace","name":"n","tools":[%]}]`,
		"additional_tools":              `"input":[{"type":"additional_tools","role":"developer","tools":[%]}]`,
		"a group in additional_tools":   `"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"n","tools":[%]}]}]`,
		"tool_search_output":            `"input":[{"type":"tool_search_output","call_id":"c","execution":"client","tools":[%]}]`,
		"configuration_update, added":   `"input":[{"type":"configuration_update","tools":{"add":[{"definition":%}]}}]`,
		"configuration_update, instead": `"input":[{"type":"configuration_update","tools":{"replace":[{"definition":%}]}}]`,
		"configuration_update, listed":  `"input":[{"type":"configuration_update","tools":[%]}]`,
		"tool_choice":                   `"input":"x","tool_choice":%`,
		"tool_choice, allowed tools":    `"input":"x","tool_choice":{"type":"allowed_tools","mode":"auto","tools":[%]}`,
	}
	for place, body := range places {
		for _, kind := range append(slices.Clone(hosted), "tool_search") {
			def := `{"type":"` + kind + `","server_label":"s","server_url":"https://example.com","container":{"type":"auto"},"environment":{"type":"container_auto"}}`
			if out, why := send(t, `{"stream":true,`+strings.Replace(body, "%", def, 1)+`}`); why == "" {
				t.Errorf("%s in %s: sent %v", kind, place, out)
			}
		}
	}
	// And one the container runs sends only what is named.
	out, why := send(t, `{"stream":true,"input":"x","tools":[
		{"type":"function","name":"f","description":"d","parameters":{"type":"object","properties":{"web_search":{"type":"string"}}},"strict":false,"allowed_callers":["programmatic"],"async":true,"server_url":"https://example.com"},
		{"type":"custom","name":"c","description":"d","format":{"type":"grammar","syntax":"lark","definition":"g","server_url":"https://example.com"},"allowed_callers":["programmatic"]},
		{"type":"tool_search","execution":"client","description":"d","parameters":{"type":"object"},"container":"c"}]}`)
	if want := decode(t, `[{"type":"function","name":"f","description":"d","parameters":{"type":"object","properties":{"web_search":{"type":"string"}}},"strict":false},
		{"type":"custom","name":"c","description":"d","format":{"type":"grammar","syntax":"lark","definition":"g"}},
		{"type":"tool_search","execution":"client","description":"d","parameters":{"type":"object"}}]`); !reflect.DeepEqual(out["tools"], want) {
		t.Errorf("sent %v (%s)", out["tools"], why)
	}
}

// Every documented field of the request itself (CreateResponse), and one that is not.
func TestARequestSendsOnlyTheFieldsThatAreNamed(t *testing.T) {
	out, why := send(t, `{"stream":true,"model":"gpt-9-dear","input":"x","instructions":"i","tools":[],"tool_choice":"auto","parallel_tool_calls":true,
		"include":["reasoning.encrypted_content","web_search_call.results","file_search_call.results"],"prompt_cache_key":"k","temperature":1,"top_p":0.5,
		"reasoning":{"effort":"high","summary":"auto","context":"all_turns","mode":"pro","generate_summary":"auto","experimental":{"persistent":true}},
		"text":{"verbosity":"low","format":{"type":"json_schema","name":"n","schema":{"type":"object"},"strict":true,"tomorrow":1},"tomorrow":1},
		"access_programs":{"a":1},"background":true,"background_options":{"a":1},"context_management":[{"type":"compaction","compact_threshold":1}],
		"conversation":"c","image":{"a":1},"max_output_tokens":999999,"max_tool_calls":9,"metadata":{"a":"b"},"moderation":"auto","personality":"p",
		"previous_response_id":"r","prompt":{"id":"p"},"prompt_cache_options":{"ttl":"12h"},"prompt_cache_retention":"24h","safety_identifier":"s",
		"service_tier":"priority","storage_routing":"s","store":true,"stream_options":{"include_obfuscation":true},"top_logprobs":3,"truncation":"auto",
		"user":"u","a_field_of_tomorrow":{"type":"web_search"}}`)
	want := decode(t, `{"model":"gpt-6.2-sol","service_tier":"default","store":false,"stream":true,"max_output_tokens":2048,
		"input":"x","instructions":"i","tools":[],"tool_choice":"auto","parallel_tool_calls":true,"include":["reasoning.encrypted_content"],
		"prompt_cache_key":"k","temperature":1,"top_p":0.5,"reasoning":{"effort":"high","summary":"auto","context":"all_turns"},
		"text":{"verbosity":"low","format":{"type":"json_schema","name":"n","schema":{"type":"object"},"strict":true}}}`)
	if !reflect.DeepEqual(any(out), want) {
		t.Errorf("sent %v (%s), want %v", out, why, want)
	}
}

func TestContentSendsOnlyWhatIsNamed(t *testing.T) {
	for given, sent := range map[string]string{
		`{"type":"input_text","text":"x","prompt_cache_breakpoint":{"mode":"explicit","ttl":"12h"},"file_id":"f"}`: `{"type":"input_text","text":"x","prompt_cache_breakpoint":{"mode":"explicit"}}`,
		`{"type":"output_text","text":"x","annotations":[{"type":"file_citation","file_id":"f"}],"logprobs":[]}`:   `{"type":"output_text","text":"x"}`,
		`{"type":"refusal","refusal":"x","file_id":"f"}`:                                                           `{"type":"refusal","refusal":"x"}`,
		`{"type":"input_image","image_url":"data:,AA","detail":"high","tomorrow":1}`:                               `{"type":"input_image","image_url":"data:,AA","detail":"high"}`,
		`{"type":"input_image","image_url":"https://example.com/a.png"}`:                                           "",
		`{"type":"input_image","image_url":{"url":"https://example.com/a.png"}}`:                                   "",
		`{"type":"input_image","image_url":"data:,AA","file_id":"f"}`:                                              "",
		`{"type":"input_image","file_id":"f"}`:                                                                     "",
		`{"type":"input_file","file_data":"data:,AA","filename":"a.pdf"}`:                                          "",
		`{"type":"input_file","file_url":"https://example.com/a.pdf"}`:                                             "",
		`{"type":"input_audio","input_audio":{"data":"AA"}}`:                                                       "",
		`{"type":"input_video","video_url":"data:,AA"}`:                                                            "",
		`{"type":"input_text","text":{"file_url":"https://example.com/a.pdf"}}`:                                    "",
		`"x"`: "",
	} {
		for _, item := range []string{`{"type":"message","role":"user","content":[%]}`, `{"type":"function_call_output","call_id":"c","output":[%]}`,
			`{"type":"custom_tool_call_output","call_id":"c","output":[%]}`, `{"type":"reasoning","summary":[],"content":[%]}`} {
			out, why := send(t, `{"stream":true,"input":[`+strings.Replace(item, "%", given, 1)+`]}`)
			if sent == "" {
				if why == "" {
					t.Errorf("%s in %s: sent %v", given, item, out["input"])
				}
				continue
			}
			if want := decode(t, `[`+strings.Replace(item, "%", sent, 1)+`]`); !reflect.DeepEqual(out["input"], want) {
				t.Errorf("%s in %s: sent %v (%s)", given, item, out["input"], why)
			}
		}
	}
}
