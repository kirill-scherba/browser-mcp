// Copyright 2026 Kirill Scherba. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package browser

import _ "embed"

// prelude is the JavaScript API every exec call starts with.
//
//go:embed api.js
var prelude string

// helpDoc is the cheat sheet browser_help returns and the browser://api
// resource serves. It is one file so the tool and the resource cannot drift.
//
//go:embed help.md
var helpDoc string

// modulePage is the screen of the module: the tab a person drives, and the
// controls for driving it.
//
//go:embed live.html
var modulePage string
