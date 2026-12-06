// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/chromedp/cdproto/input"
)

// keyDef is one keyboard key as the browser expects it.
type keyDef struct {
	Key  string
	Code string
	VK   int64
	Text string
}

var namedKeys = map[string]keyDef{
	"enter":      {"Enter", "Enter", 13, "\r"},
	"return":     {"Enter", "Enter", 13, "\r"},
	"tab":        {"Tab", "Tab", 9, ""},
	"escape":     {"Escape", "Escape", 27, ""},
	"esc":        {"Escape", "Escape", 27, ""},
	"backspace":  {"Backspace", "Backspace", 8, ""},
	"delete":     {"Delete", "Delete", 46, ""},
	"del":        {"Delete", "Delete", 46, ""},
	"space":      {" ", "Space", 32, " "},
	"arrowup":    {"ArrowUp", "ArrowUp", 38, ""},
	"up":         {"ArrowUp", "ArrowUp", 38, ""},
	"arrowdown":  {"ArrowDown", "ArrowDown", 40, ""},
	"down":       {"ArrowDown", "ArrowDown", 40, ""},
	"arrowleft":  {"ArrowLeft", "ArrowLeft", 37, ""},
	"left":       {"ArrowLeft", "ArrowLeft", 37, ""},
	"arrowright": {"ArrowRight", "ArrowRight", 39, ""},
	"right":      {"ArrowRight", "ArrowRight", 39, ""},
	"home":       {"Home", "Home", 36, ""},
	"end":        {"End", "End", 35, ""},
	"pageup":     {"PageUp", "PageUp", 33, ""},
	"pagedown":   {"PageDown", "PageDown", 34, ""},
	"insert":     {"Insert", "Insert", 45, ""},
	"f1":         {"F1", "F1", 112, ""},
	"f2":         {"F2", "F2", 113, ""},
	"f3":         {"F3", "F3", 114, ""},
	"f4":         {"F4", "F4", 115, ""},
	"f5":         {"F5", "F5", 116, ""},
	"f6":         {"F6", "F6", 117, ""},
	"f7":         {"F7", "F7", 118, ""},
	"f8":         {"F8", "F8", 119, ""},
	"f9":         {"F9", "F9", 120, ""},
	"f10":        {"F10", "F10", 121, ""},
	"f11":        {"F11", "F11", 122, ""},
	"f12":        {"F12", "F12", 123, ""},
}

// pressKey sends one key or a combination such as "Control+a".
func (t *Tab) pressKey(combo string, delay time.Duration) error {
	combo = strings.TrimSpace(combo)
	if combo == "" {
		return errors.New("empty key")
	}
	parts := strings.Split(combo, "+")
	keyPart := parts[len(parts)-1]
	var mods input.Modifier
	for _, m := range parts[:len(parts)-1] {
		switch strings.ToLower(strings.TrimSpace(m)) {
		case "alt", "option":
			mods |= input.ModifierAlt
		case "control", "ctrl":
			mods |= input.ModifierCtrl
		case "meta", "cmd", "command", "win", "super":
			mods |= input.ModifierMeta
		case "shift":
			mods |= input.ModifierShift
		default:
			return fmt.Errorf("unknown modifier %q", m)
		}
	}

	def, ok := namedKeys[strings.ToLower(keyPart)]
	if !ok {
		r := []rune(keyPart)
		if len(r) != 1 {
			return fmt.Errorf("unknown key %q", keyPart)
		}
		ch := r[0]
		def = keyDef{Key: string(ch), Text: string(ch)}
		switch {
		case ch >= 'a' && ch <= 'z':
			def.Code = "Key" + strings.ToUpper(string(ch))
			def.VK = int64(unicode.ToUpper(ch))
		case ch >= 'A' && ch <= 'Z':
			def.Code = "Key" + string(ch)
			def.VK = int64(ch)
		case ch >= '0' && ch <= '9':
			def.Code = "Digit" + string(ch)
			def.VK = int64(ch)
		}
		if mods&input.ModifierShift != 0 && len(r) == 1 {
			def.Key = strings.ToLower(string(ch))
		}
	}

	// A printable key with no modifiers is a text key: send it as keyDown with
	// text, which is what makes the browser insert a character.
	if def.Text != "" && mods == 0 {
		err := t.run(func(ctx context.Context) error {
			return input.DispatchKeyEvent(input.KeyDown).
				WithKey(def.Key).WithCode(def.Code).
				WithWindowsVirtualKeyCode(def.VK).
				WithText(def.Text).WithUnmodifiedText(def.Text).
				Do(ctx)
		}, t.b.opts.DefaultTimeout)
		if err != nil {
			return err
		}
		if delay > 0 {
			time.Sleep(delay)
		}
		return t.run(func(ctx context.Context) error {
			return input.DispatchKeyEvent(input.KeyUp).
				WithKey(def.Key).WithCode(def.Code).
				WithWindowsVirtualKeyCode(def.VK).
				Do(ctx)
		}, t.b.opts.DefaultTimeout)
	}

	// Everything else is a raw key: the shortcuts (Control+a), Enter in a form,
	// Tab moving focus.
	err := t.run(func(ctx context.Context) error {
		return input.DispatchKeyEvent(input.KeyRawDown).
			WithKey(def.Key).WithCode(def.Code).
			WithWindowsVirtualKeyCode(def.VK).
			WithModifiers(mods).
			Do(ctx)
	}, t.b.opts.DefaultTimeout)
	if err != nil {
		return err
	}
	if delay > 0 {
		time.Sleep(delay)
	}
	return t.run(func(ctx context.Context) error {
		return input.DispatchKeyEvent(input.KeyUp).
			WithKey(def.Key).WithCode(def.Code).
			WithWindowsVirtualKeyCode(def.VK).
			WithModifiers(mods).
			Do(ctx)
	}, t.b.opts.DefaultTimeout)
}

// asErr is errors.As without the ceremony at every call site.
func asErr[T error](err error, target *T) bool { return errors.As(err, target) }

// containsFold reports whether s contains needle, ignoring case.
func containsFold(s, needle string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(needle))
}
