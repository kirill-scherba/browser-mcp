// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"encoding/base64"
	"hash/crc32"
	"sync"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// frameGap is the fastest the window is asked to repaint. Chrome draws faster
// than a person can read, and a picture that arrives forty times a second is a
// core spent on decoding: ten to twelve frames a second is the point where a
// scroll looks continuous and nothing is wasted (07.12.2026).
const frameGap = 60 * time.Millisecond

// frameSink is the newest picture of the watched tab and a way to be woken when
// another one arrives.
//
// The pictures come from Chrome's own screencast: the browser sends a frame
// only when the page actually repainted, so a still page produces no frames at
// all — no capture, no JPEG encode, and nothing for the window to decode. This
// is the answer to "why send the same picture again" (07.12.2026).
type frameSink struct {
	mu       sync.Mutex
	jpeg     []byte
	at       time.Time
	wait     chan struct{} // closed when a picture is worth sending
	notified time.Time
	pending  bool
	hash     uint32 // of the last frame taken, so the same picture is never drawn twice
}

func newFrameSink() *frameSink { return &frameSink{wait: make(chan struct{})} }

// put takes a frame from the browser. A frame that comes sooner than frameGap
// replaces the stored one and is delivered by a trailing flush, so the last
// picture of a burst is never lost.
func (f *frameSink) put(jpeg []byte) {
	if len(jpeg) == 0 {
		return
	}
	sum := crc32.ChecksumIEEE(jpeg)
	f.mu.Lock()
	defer f.mu.Unlock()
	// Chrome may hand over a frame it has drawn again without a change: the same
	// bytes must not travel to the window and be decoded there (07.12.2026).
	if sum == f.hash {
		return
	}
	f.hash = sum
	f.jpeg, f.at = jpeg, time.Now()
	gap := f.at.Sub(f.notified)
	if gap >= frameGap {
		f.notified = f.at
		f.pending = false
		f.wake()
		return
	}
	if !f.pending {
		f.pending = true
		time.AfterFunc(frameGap-gap, f.flush)
	}
}

func (f *frameSink) flush() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.pending {
		return
	}
	f.pending = false
	f.notified = time.Now()
	f.wake()
}

// wake releases the waiters. It must be called with the lock held.
func (f *frameSink) wake() {
	close(f.wait)
	f.wait = make(chan struct{})
}

// next waits for a picture newer than after, and returns nil when nothing has
// changed within the timeout.
func (f *frameSink) next(after time.Time, timeout time.Duration) ([]byte, time.Time) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		f.mu.Lock()
		jpeg, at, wait := f.jpeg, f.at, f.wait
		f.mu.Unlock()
		if at.After(after) {
			return jpeg, at
		}
		select {
		case <-wait:
		case <-timer.C:
			return nil, after
		}
	}
}

// startScreencast asks Chrome to draw frames for this tab into sink. It is a
// no-op when the tab is already being watched.
func (t *Tab) startScreencast(sink *frameSink, maxWidth int) error {
	t.castMu.Lock()
	defer t.castMu.Unlock()
	if t.castOn {
		return nil
	}
	chromedp.ListenTarget(t.ctx, func(ev any) {
		f, ok := ev.(*page.EventScreencastFrame)
		if !ok {
			return
		}
		jpeg, err := base64.StdEncoding.DecodeString(f.Data)
		if err != nil {
			return
		}
		t.castSeen.Add(1)
		sink.put(jpeg)
		// Chrome waits for the acknowledgement of a frame before sending the
		// next one. It is a round trip, so it must not hold the event loop.
		go acknowledgeFrame(t.ctx, f.SessionID)
	})
	err := t.run(func(ctx context.Context) error {
		return page.StartScreencast().
			WithFormat(page.ScreencastFormatJpeg).
			WithQuality(62).
			WithMaxWidth(int64(maxWidth)).
			WithEveryNthFrame(1).
			Do(ctx)
	}, 10*time.Second)
	if err != nil {
		return err
	}
	t.castOn = true
	return nil
}

func acknowledgeFrame(parent context.Context, sessionID int64) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	_ = chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return page.ScreencastFrameAck(sessionID).Do(ctx)
	}))
}

// stopScreencast stops the frames of this tab, if it is being watched.
func (t *Tab) stopScreencast() {
	t.castMu.Lock()
	defer t.castMu.Unlock()
	if !t.castOn {
		return
	}
	t.castOn = false
	_ = t.run(func(ctx context.Context) error { return page.StopScreencast().Do(ctx) }, 5*time.Second)
}
