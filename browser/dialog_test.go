// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"strings"
	"testing"
	"time"
)

// TestDialogsAreAnswered is the regression test for a page that asks a question:
// a confirm used to block every call on the tab until the operation timeout.
func TestDialogsAreAnswered(t *testing.T) {
	s := newTestSession(t)
	srv := newTestServer(t)
	if res := s.Exec(`t.goto("`+srv.URL+`")`, 40*time.Second); !res.OK {
		t.Fatalf("%s", res.Error)
	}

	// alert is accepted by default, so the call returns and the dialog is recorded.
	start := time.Now()
	res := s.Exec(`
		t.eval("alert('saved')");
		t.dialogs()
	`, 30*time.Second)
	if !res.OK {
		t.Fatalf("alert blocked or failed: %s", res.Error)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("the alert was not answered quickly: %s", time.Since(start))
	}
	got, _ := res.Value.(map[string]any)
	list, _ := got["dialogs"].([]any)
	if len(list) != 1 {
		t.Fatalf("dialogs = %v", res.Value)
	}
	d, _ := list[0].(map[string]any)
	if d["type"] != "alert" || d["action"] != "accepted" || !strings.Contains(d["message"].(string), "saved") {
		t.Fatalf("dialog record = %v", d)
	}

	// confirm is dismissed by default: no consent on someone's behalf.
	res = s.Exec(`({answer: t.eval("confirm('delete?')"), dialogs: t.dialogs()})`, 30*time.Second)
	if !res.OK {
		t.Fatalf("confirm blocked: %s", res.Error)
	}
	value, _ := res.Value.(map[string]any)
	if value["answer"] != false {
		t.Fatalf("confirm returned %v, want false (dismissed)", value["answer"])
	}

	// With an explicit policy and a prompt text, the answer is given.
	res = s.Exec(`
		t.dialogPolicy("accept", "Baron");
		var answer = t.eval("prompt('name?')");
		({answer: answer, dialogs: t.dialogs({clear: true})})
	`, 30*time.Second)
	if !res.OK {
		t.Fatalf("prompt blocked: %s", res.Error)
	}
	value, _ = res.Value.(map[string]any)
	if value["answer"] != "Baron" {
		t.Fatalf("prompt returned %v, want Baron", value["answer"])
	}
}
