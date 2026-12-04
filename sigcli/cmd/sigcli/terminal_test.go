package main

import (
	"io"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

// The tests read what a person at a terminal would, unless they ask for
// JSON: piped output is tested where it is decided (internal/out).
func init() { out.Terminal = func(io.Writer) bool { return true } }
