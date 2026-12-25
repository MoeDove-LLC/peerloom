package routerops

import _ "embed"

// Script is what an operator installs on each router host.
//
//go:embed peerloom-router-update.sh
var Script string
