// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// ResponseInfo is one answer the page received.
type ResponseInfo struct {
	RequestID string    `json:"request_id"`
	URL       string    `json:"url"`
	Method    string    `json:"method,omitempty"`
	Status    int64     `json:"status"`
	Mime      string    `json:"mime,omitempty"`
	At        time.Time `json:"at"`
}

// WaitForResponse waits until the page gets an answer whose URL contains url and
// whose status matches, then returns it. Pages that render from JSON are read
// from their data instead of their DOM: one call instead of a scraping loop.
func (t *Tab) WaitForResponse(url string, status int64, timeout time.Duration) (ResponseInfo, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		t.respMu.Lock()
		for i := len(t.responses) - 1; i >= 0; i-- {
			r := t.responses[i]
			if url != "" && !strings.Contains(r.URL, url) {
				continue
			}
			if status != 0 && r.Status != status {
				continue
			}
			t.respMu.Unlock()
			return r, nil
		}
		t.respMu.Unlock()

		if time.Now().After(deadline) {
			return ResponseInfo{}, fmt.Errorf("no response matching %q (status %d) within %s", url, status, timeout)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Responses lists what the page received, newest last.
func (t *Tab) Responses() []ResponseInfo {
	t.respMu.Lock()
	defer t.respMu.Unlock()
	out := make([]ResponseInfo, len(t.responses))
	copy(out, t.responses)
	return out
}

// ResponseBody reads the body of a response that was already received.
func (t *Tab) ResponseBody(requestID string) (string, error) {
	var body string
	err := t.run(func(ctx context.Context) error {
		b, err := network.GetResponseBody(network.RequestID(requestID)).Do(ctx)
		if err != nil {
			return err
		}
		body = string(b)
		return nil
	}, 20*time.Second)
	return body, err
}

// collectResponses keeps the last responses of the tab for the waits above.
func (t *Tab) collectResponses() {
	chromedp.ListenTarget(t.ctx, func(ev any) {
		e, ok := ev.(*network.EventResponseReceived)
		if !ok || e.Response == nil {
			return
		}
		info := ResponseInfo{
			RequestID: string(e.RequestID),
			URL:       e.Response.URL,
			Status:    e.Response.Status,
			Mime:      e.Response.MimeType,
			At:        time.Now(),
		}
		if e.Type != "" {
			info.Method = strings.ToUpper(string(e.Type))
		}
		t.respMu.Lock()
		t.responses = append(t.responses, info)
		if len(t.responses) > 300 {
			t.responses = t.responses[len(t.responses)-300:]
		}
		t.respMu.Unlock()
	})
	_ = t.run(func(ctx context.Context) error {
		return network.Enable().Do(ctx)
	}, 10*time.Second)
}
