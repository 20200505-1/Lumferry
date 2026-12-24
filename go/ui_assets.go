// SPDX-License-Identifier: GPL-3.0-only

package main

import _ "embed"

// uiIndexHTML is the single-file console page, compiled into the exe so the
// application needs no files next to it.
//
//go:embed web/index.html
var uiIndexHTML []byte
