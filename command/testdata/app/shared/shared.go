// Package shared has what the server and the browser both know.
package shared

import "pkg.termer.net/kwyte/css"

// Version changes together in both.
const Version = "one"

// Box is the class of the text.
var Box = css.Class("box", `color: rgb(1, 1, 1)`)

// Reply is what the server sends.
type Reply struct {
	Text string
}
