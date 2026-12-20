// SPDX-License-Identifier: LGPL-2.0-or-later

package flame

import _ "embed"

//go:embed NOTICE.md
var noticeText string

//go:embed COPYING
var licenseText string

// License returns the attribution notices and the text of the licence. A
// program that displays copyright notices can include it.
func License() string { return noticeText + "\n" + licenseText }
