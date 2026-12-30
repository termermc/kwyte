// Package view shows what the server sent, and counts clicks.
package view

import (
	"strconv"
	"syscall/js"

	"example.com/app/shared"
)

var count int

func label() string { return "clicked " + strconv.Itoa(count) }

// Refresh renders the page again.
func Refresh(_, _ js.Value) { render() }

func render() {
	document := js.Global().Get("document")
	reply := shared.Reply{Text: document.Get("body").Get("dataset").Get("text").String()}
	document.Call("getElementById", "client").Set("textContent", shared.Version+" "+reply.Text)
	document.Call("getElementById", "client").Set("className", shared.Box)
	document.Call("querySelector", "button").Set("textContent", label())
}

// Start shows it.
func Start() {
	js.Global().Get("document").Call("querySelector", "button").Set("onclick", js.FuncOf(func(js.Value, []js.Value) any {
		count++
		render()
		return nil
	}))
	render()
}
