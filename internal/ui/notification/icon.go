package notification

import _ "embed"

// Icon is the PNG data for the Crush icon, used for native notifications.
//
//go:embed crush-icon-solo.png
var Icon []byte
