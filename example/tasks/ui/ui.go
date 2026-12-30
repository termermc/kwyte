// Package ui is a small framework in the style of React: components are functions that
// return what to show, and hooks keep their state. It shows what a framework needs to work
// with Kwyte, which is the function Refresh in ui_js.go.
//
// It also compiles outside of browsers, where nothing can be rendered, so that editors and
// package css can load the code of apps.
package ui

import (
	"slices"

	"pkg.termer.net/esgo/meta"
)

// Node is what to show: an element, text, a component, or a group of nodes.
type Node struct {
	tag, text, key string // the tag of text is #text, and that of a group is empty
	attrs          map[string]string
	events         map[string]func(e Event)
	kids           []Node
	component      *component
}

// Item is a part of an element: a Node, Attr, On, or Key.
type Item interface{ add(n *Node) }

// Attr is an attribute. The attribute value also changes what is in an input.
type Attr struct{ Name, Value string }

// On handles an event.
type On struct {
	Name string
	F    func(e Event)
}

// Event is an event of the DOM.
type Event = meta.Value

// Key identifies a node among its siblings, so that it keeps its state when it moves.
type Key string

func (n Node) add(to *Node) { to.kids = append(to.kids, n) }
func (k Key) add(to *Node)  { to.key = string(k) }

func (a Attr) add(to *Node) {
	if to.attrs == nil {
		to.attrs = map[string]string{}
	}
	to.attrs[a.Name] = a.Value
}

func (o On) add(to *Node) {
	if to.events == nil {
		to.events = map[string]func(e Event){}
	}
	to.events[o.Name] = o.F
}

// El returns an element.
func El(tag string, items ...Item) Node {
	n := Node{tag: tag}
	for _, item := range items {
		item.add(&n)
	}
	return n
}

// Text returns text.
func Text(s string) Node { return Node{tag: "#text", text: s} }

// Group returns nodes without an element around them.
func Group(kids ...Node) Node { return Node{kids: kids} }

// Class is the attribute class.
func Class(name string) Attr { return Attr{"class", name} }

type component struct {
	f    meta.Value
	call func(f meta.Value) Node // calls f or a newer version of it
}

// C returns a component with its props. Items can only be keys.
func C[P any](f func(P) Node, props P, key ...Key) Node {
	n := Node{component: &component{value(f), func(f meta.Value) Node { return invoke(f, props) }}}
	for _, k := range key {
		k.add(&n)
	}
	return n
}

// instance is a component that is on the page.
type instance struct {
	at      *mounted
	f       meta.Value // what rendered it last
	hooks   []*hook
	next    int
	dirty   bool
	removed bool
}

// hook is a state or an effect.
type hook struct {
	state meta.Value // the *state[T] of UseState
	ran   bool
	deps  []string
	stop  func()
}

// current is the component that renders.
var current *instance

// use returns the next hook of the current component, and whether it is new.
func use() (h *hook, isNew bool) {
	in := current
	if in == nil {
		panic("ui: hooks only work in components")
	}
	in.next++
	if in.next <= len(in.hooks) {
		return in.hooks[in.next-1], false
	}
	h = &hook{}
	in.hooks = append(in.hooks, h)
	return h, true
}

// drop removes all hooks from i.
func (in *instance) drop(i int) {
	for _, h := range in.hooks[i:] {
		if h.stop != nil {
			h.stop()
		}
	}
	in.hooks = in.hooks[:i]
}

type state[T any] struct {
	value T
	set   func(T)
}

// UseState returns a value of the component, and a function that changes it and renders the
// component again.
func UseState[T any](initial T) (T, func(T)) {
	h, isNew := use()
	if isNew {
		in, s := current, &state[T]{value: initial}
		s.set = func(v T) {
			s.value = v
			in.update()
		}
		h.state = value(s)
	}
	s := stateOf[T](h.state)
	return s.value, s.set
}

// UseEffect calls f once the component is on the page, and again when deps are others than
// before. What f returns runs before that, and when the component is gone. It can be nil.
func UseEffect(f func() (stop func()), deps ...string) {
	h, _ := use()
	if h.ran && !refreshing && slices.Equal(h.deps, deps) {
		return
	}
	h.ran, h.deps = true, deps
	in := current
	effects = append(effects, func() {
		if in.removed {
			return
		}
		if h.stop != nil {
			h.stop()
		}
		h.stop = f()
	})
}

var (
	effects    []func() // to run after rendering
	refreshing bool     // everything renders again, because its code changed
)
