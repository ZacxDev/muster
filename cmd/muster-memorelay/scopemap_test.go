package main

import (
	"reflect"
	"testing"
)

func TestParseScopeMap(t *testing.T) {
	got, err := ParseScopeMap(" widgets = widgets-clone , widgets ,widgets ; gadgets=gadgets ; ")
	if err != nil {
		t.Fatal(err)
	}
	want := ScopeMap{"widgets": {"widgets", "widgets-clone"}, "gadgets": {"gadgets"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parsed %v, want %v", got, want)
	}
	if s := got.String(); s != "gadgets=gadgets;widgets=widgets,widgets-clone" {
		t.Fatalf("String() = %q", s)
	}
	if m, err := ParseScopeMap(""); err != nil || len(m) != 0 {
		t.Fatalf("empty spec: %v, %v; want an empty map", m, err)
	}
	for _, bad := range []string{
		"widgets",               // no =
		"widgets=",              // no scope
		"widgets=a,,b",          // an empty scope
		"Widgets=widgets",       // not normalised
		"widgets=Widgets-Clone", // not normalised
		"widgets=a;widgets=b",   // a repository twice
		"wid gets=widgets",      // not normalised
		"=widgets",              // no repository
		"widgets=-x",            // not normalised
	} {
		if _, err := ParseScopeMap(bad); err == nil {
			t.Errorf("ParseScopeMap(%q) was accepted", bad)
		}
	}
}
