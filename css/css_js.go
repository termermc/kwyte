//go:build js

// Package css has the styles of an app. In a browser there are only their names, and the
// CSS is in files. The functions are inlined, so that it is not in the code either.
package css

type Sheet struct{}

var Global = New("styles")

//js:inline
func New(name string) *Sheet { return nil }

//js:inline
func Vendor(name, text string) *Sheet { return nil }

//js:inline
func Class(name, body string) string { return name }

//js:inline
func Keyframes(name, body string) string { return name }

//js:inline
func FontFace(body string) struct{} { return struct{}{} }

//js:inline
func Raw(text string) struct{} { return struct{}{} }

//js:inline
func (s *Sheet) Class(name, body string) string { return name }

//js:inline
func (s *Sheet) Keyframes(name, body string) string { return name }

//js:inline
func (s *Sheet) FontFace(body string) struct{} { return struct{}{} }
