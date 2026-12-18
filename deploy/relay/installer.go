// Package relaydeploy embeds the reviewed installer from the same source revision as the desktop.
package relaydeploy

import _ "embed"

//go:embed install.sh
var Installer string
