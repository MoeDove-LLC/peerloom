// Package peerloom holds the licences that go with every copy of the program.
package peerloom

import _ "embed"

// about names the authors, IXP Manager among them, and what was changed.
//
//go:embed COPYRIGHT
var about string

//go:embed LICENSE
var own string

// others is made by web/write-notices.ts.
//
//go:embed THIRD-PARTY-NOTICES
var others string

// Licenses is the text of all of them.
func Licenses() string {
	return about + "\nThe licence follows, and after it those of the parts by others.\n\n" + own + "\n" + others
}
