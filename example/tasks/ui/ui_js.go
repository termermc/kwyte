//go:build js

package ui

import (
	"syscall/js"

	"pkg.termer.net/esgo/meta"
)

// mounted is a node that is on the page.
type mounted struct {
	node   Node
	parent *mounted
	el     js.Value // null for a component or group
	kids   []*mounted
	in     *instance
}

func value(v any) meta.Value { return js.ValueOf(v) }

func stateOf[T any](v meta.Value) *state[T] { return meta.As[*state[T]](v) }

func invoke[P any](f meta.Value, props P) Node { return meta.As[func(P) Node](f)(props) }

var (
	root   *mounted
	queue  []*instance
	latest js.Value // see Refresh
)

// Render shows a node in the element with an ID.
func Render(id string, n Node) {
	root = &mounted{el: js.Global().Get("document").Call("getElementById", id)}
	root.children([]Node{n})
	settle()
}

// Refresh renders everything again after functions were replaced, for browser.Config of
// Kwyte. newest returns the newest version of a function. As in React, components keep their
// state unless their hooks are others than before. The other argument is for frameworks
// whose components are functions that return functions.
func Refresh(newest, _ js.Value) {
	latest = newest
	if root == nil {
		return
	}
	refreshing = true
	root.children([]Node{root.kids[0].node})
	refreshing = false
	settle()
}

func (c *component) newest() js.Value {
	if latest.IsUndefined() {
		return c.f
	}
	return latest.Invoke(c.f)
}

// settle runs the effects of what rendered.
func settle() {
	list := effects
	effects = nil
	for _, f := range list {
		f()
	}
}

// update renders the component again soon, once for all changes until then.
func (in *instance) update() {
	if in.dirty || in.removed {
		return
	}
	in.dirty = true
	queue = append(queue, in)
	if len(queue) > 1 {
		return
	}
	js.Global().Call("queueMicrotask", js.FuncOf(func(js.Value, []js.Value) any {
		list := queue
		queue = nil
		for _, in := range list {
			if in.dirty && !in.removed {
				in.at.render()
				in.at.host().place()
			}
		}
		settle()
		return nil
	}))
}

// render calls the function of a component.
func (m *mounted) render() {
	before := current
	current = m.in
	f := m.node.component.newest()
	if refreshing && m.in.f.Truthy() && hooksOf(m.in.f) != hooksOf(f) {
		m.in.drop(0)
	}
	m.in.f, m.in.next, m.in.dirty = f, 0, false
	n := m.node.component.call(f)
	m.in.drop(m.in.next)
	current = before
	m.children([]Node{n})
}

// hooksOf returns the code of the hooks in a component.
func hooksOf(f js.Value) string {
	calls := f.Call("toString").Call("match", js.Global().Get("RegExp").New(`\bUse[A-Z]\w*\(.*`, "g"))
	if calls.IsNull() {
		return ""
	}
	return calls.Call("join", "\n").String()
}

// host returns the closest element.
func (m *mounted) host() *mounted {
	for m.el.IsNull() || m.el.IsUndefined() {
		m = m.parent
	}
	return m
}

func (m *mounted) isElement() bool { return !m.el.IsNull() && !m.el.IsUndefined() }

func same(a, b Node) bool {
	if a.tag != b.tag || a.key != b.key || (a.component == nil) != (b.component == nil) {
		return false
	}
	return a.component == nil || a.component.newest().Equal(b.component.newest())
}

// children makes nodes the children of m, and keeps those that it had already.
func (m *mounted) children(nodes []Node) {
	old := m.kids
	m.kids = nil
	used := map[*mounted]bool{}
	for i, n := range nodes {
		var kid *mounted
		if n.key == "" && i < len(old) && !used[old[i]] && same(old[i].node, n) {
			kid = old[i]
		} else {
			for _, o := range old {
				if !used[o] && same(o.node, n) {
					kid = o
					break
				}
			}
		}
		if kid == nil {
			kid = &mounted{parent: m, el: js.Null()}
			kid.create(n)
		}
		used[kid] = true
		kid.patch(n)
		m.kids = append(m.kids, kid)
	}
	for _, o := range old {
		if !used[o] {
			o.remove()
		}
	}
	if m.isElement() {
		m.place()
	}
}

func (m *mounted) create(n Node) {
	document := js.Global().Get("document")
	switch {
	case n.component != nil:
		m.in = &instance{at: m}
	case n.tag == "#text":
		m.el = document.Call("createTextNode", n.text)
	case n.tag != "":
		m.el = document.Call("createElement", n.tag)
	}
	m.node = Node{tag: n.tag, text: n.text}
}

func (m *mounted) patch(n Node) {
	old := m.node
	m.node = n
	switch {
	case n.component != nil:
		m.render()
		return
	case n.tag == "#text":
		if n.text != old.text {
			m.el.Set("data", n.text)
		}
		return
	case n.tag == "":
		m.children(n.kids)
		return
	}
	for name := range old.attrs {
		if _, ok := n.attrs[name]; !ok {
			m.el.Call("removeAttribute", name)
		}
	}
	for name, value := range n.attrs {
		if name == "value" {
			if m.el.Get("value").String() != value {
				m.el.Set("value", value)
			}
		} else if was, ok := old.attrs[name]; !ok || was != value {
			m.el.Call("setAttribute", name, value)
		}
	}
	for name := range n.events {
		if old.events[name] == nil {
			m.el.Call("addEventListener", name, js.FuncOf(func(_ js.Value, args []js.Value) any {
				if f := m.node.events[name]; f != nil {
					f(args[0])
				}
				return nil
			}))
		}
	}
	m.children(n.kids)
}

func (m *mounted) remove() {
	for _, k := range m.kids {
		k.remove()
	}
	if m.in != nil {
		m.in.removed = true
		m.in.drop(0)
	}
}

// nodes returns the DOM nodes of m, which are several for a group.
func (m *mounted) nodes(list []js.Value) []js.Value {
	if m.isElement() {
		return append(list, m.el)
	}
	for _, k := range m.kids {
		list = k.nodes(list)
	}
	return list
}

// place puts the DOM nodes of the children into the element, and removes all others.
func (m *mounted) place() {
	at := m.el.Get("firstChild")
	var list []js.Value
	for _, k := range m.kids {
		list = k.nodes(list)
	}
	for _, el := range list {
		if el.Equal(at) {
			at = at.Get("nextSibling")
			continue
		}
		m.el.Call("insertBefore", el, at)
	}
	for !at.IsNull() {
		next := at.Get("nextSibling")
		at.Call("remove")
		at = next
	}
}
