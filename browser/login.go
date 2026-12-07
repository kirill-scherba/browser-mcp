// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import (
	"fmt"
	"regexp"
	"strings"
)

// LoginForm describes the sign-in fields of the page a person is looking at.
// The person types into real password fields in the window; the values go to
// these nodes and nowhere else — not into chat, not into a log (07.12.2026).
type LoginForm struct {
	Email    string `json:"email,omitempty"`
	Password string `json:"password,omitempty"`
	Submit   string `json:"submit,omitempty"`
	Site     string `json:"site,omitempty"`
}

var emailHints = regexp.MustCompile(`(?i)email|e-mail|почт|логин|login|user`)
var passwordHints = regexp.MustCompile(`(?i)парол|password|passwd`)
var submitHints = regexp.MustCompile(`(?i)^(войти|вход|sign in|log in|login|submit|далее|next)$`)

// DetectLoginForm looks at the page and says which fields a sign-in needs.
func (t *Tab) DetectLoginForm() (LoginForm, error) {
	form := LoginForm{Site: hostOf(t.URL())}

	nodes, err := t.axNodes()
	if err != nil {
		return LoginForm{}, err
	}
	for _, n := range nodes {
		if n.ignored {
			continue
		}
		role := strings.ToLower(n.role)
		switch role {
		case "textbox", "searchbox":
			ref := t.setRef(n.backend)
			if form.Password == "" && (passwordHints.MatchString(n.name) || t.isPasswordNode(n.backend)) {
				form.Password = ref
			} else if form.Email == "" && emailHints.MatchString(n.name) {
				form.Email = ref
			}
		case "button":
			if form.Submit == "" && submitHints.MatchString(n.name) {
				form.Submit = t.setRef(n.backend)
			}
		}
	}
	if form.Email == "" && form.Password == "" {
		return LoginForm{}, fmt.Errorf("no sign-in fields on this page")
	}
	return form, nil
}

// FillLogin puts the credentials into the fields a person pointed at, and never
// returns them anywhere else.
func (t *Tab) FillLogin(form LoginForm, email, password string) error {
	if form.Email != "" && email != "" {
		if _, err := t.Fill(Selector{Ref: form.Email}, email); err != nil {
			return fmt.Errorf("email: %w", err)
		}
	}
	if form.Password != "" && password != "" {
		if _, err := t.Fill(Selector{Ref: form.Password}, password); err != nil {
			return fmt.Errorf("password: %w", err)
		}
	}
	return nil
}

// hostOf is the site a person is about to give their password to: it is shown in
// the window, so the site cannot be changed under the form unnoticed.
func hostOf(u string) string {
	u = strings.TrimPrefix(u, "https://")
	u = strings.TrimPrefix(u, "http://")
	if i := strings.IndexByte(u, '/'); i >= 0 {
		u = u[:i]
	}
	return u
}
