//go:build !js

package ui

import "pkg.termer.net/esgo/meta"

type mounted struct{}

func (in *instance) update() {}

func value(any) (v meta.Value) { return v }

func stateOf[T any](meta.Value) *state[T] { return nil }

func invoke[P any](meta.Value, P) Node { return Node{} }

// Render only works in a browser.
func Render(id string, n Node) { panic("ui: Render only works in a browser") }
