package window

import _ "embed"

// Icon is the app's icon, 256 px: packaging/icon.py draws it.
//
//go:embed vramless.png
var Icon []byte
