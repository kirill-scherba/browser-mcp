// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseSelector(t *testing.T) {
	cases := []struct {
		raw  string
		want Selector
	}{
		{`"e12"`, Selector{Ref: "e12"}},
		{`"css=#main > button"`, Selector{CSS: "#main > button"}},
		{`"#main > button"`, Selector{CSS: "#main > button"}},
		{`"text=Отправить"`, Selector{Text: "Отправить"}},
		{`"//a[2]"`, Selector{XPath: "//a[2]"}},
		{`"label=Name"`, Selector{Label: "Name"}},
		{`"testid=submit"`, Selector{TestID: "submit"}},
		{`{"role":"button","name":"Save"}`, Selector{Role: "button", Name: "Save"}},
		{`{"css":"a","index":2}`, Selector{CSS: "a", Index: 2}},
	}
	for _, c := range cases {
		got, err := ParseSelector(json.RawMessage(c.raw))
		if err != nil {
			t.Fatalf("%s: %v", c.raw, err)
		}
		if got != c.want {
			t.Fatalf("%s: got %+v, want %+v", c.raw, got, c.want)
		}
	}
}

func TestParseSelectorRejectsEmpty(t *testing.T) {
	if _, err := ParseSelector(json.RawMessage(`{}`)); err == nil {
		t.Fatal("an empty selector must be an error")
	}
	if _, err := ParseSelector(nil); err == nil {
		t.Fatal("a missing selector must be an error")
	}
}

func TestSelectorString(t *testing.T) {
	if got := (Selector{Role: "button", Name: "Save"}).String(); got != `role=button name="Save"` {
		t.Fatalf("got %q", got)
	}
}

func TestHelpSections(t *testing.T) {
	for _, topic := range []string{"tabs", "navigation", "looking", "acting", "waiting", "result"} {
		section, ok := helpSection(topic)
		if !ok {
			t.Fatalf("section %q is missing from help.md", topic)
		}
		if !strings.HasPrefix(section, "## ") {
			t.Fatalf("section %q does not start with a heading", topic)
		}
	}
	if _, ok := helpSection("nothing"); ok {
		t.Fatal("unknown topic must not resolve")
	}
}

func TestEveryHelpTopicResolves(t *testing.T) {
	topics := helpTopics()
	if len(topics) < 10 {
		t.Fatalf("the cheat sheet has only %d sections: %v", len(topics), topics)
	}
	for _, topic := range topics {
		if _, ok := helpSection(topic); !ok {
			t.Fatalf("section %q is advertised but does not resolve", topic)
		}
	}
}

func TestDesktopUserAgent(t *testing.T) {
	ua := desktopUserAgent("HeadlessChrome/156.0.8078.79")
	if strings.Contains(ua, "Headless") {
		t.Fatalf("user agent still says headless: %s", ua)
	}
	if !strings.Contains(ua, "Chrome/156.0.8078.79") {
		t.Fatalf("user agent lost the version: %s", ua)
	}
}

func TestExecResultCarriesImages(t *testing.T) {
	res := ExecResult{
		OK:     true,
		Value:  "done",
		Images: []Image{{MIME: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}},
	}
	out := execResult(res)
	if out.IsError {
		t.Fatal("a successful result must not be an error")
	}
	if len(out.Content) != 2 {
		t.Fatalf("content = %d, want text and one image", len(out.Content))
	}
}

func TestExecResultMarksFailure(t *testing.T) {
	out := execResult(ExecResult{OK: false, Error: "no element matching css=#x"})
	if !out.IsError {
		t.Fatal("a failed exec must be an error result")
	}
}

func TestPreludeCompiles(t *testing.T) {
	s := NewSession(New(DefaultOptions()))
	if s.rt == nil {
		t.Fatal("session has no runtime")
	}
	if helpDoc == "" || prelude == "" {
		t.Fatal("embedded assets are empty")
	}
}
