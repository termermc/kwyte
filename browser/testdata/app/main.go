package main

import (
	"context"
	"strconv"
	"syscall/js"

	//js:dynamic
	"example.com/app/lazy"
	"example.com/app/text"
	"pkg.termer.net/esgo/dom"
	"pkg.termer.net/esgo/example/ui"
	"pkg.termer.net/esgo/meta"
)

func open() { meta.MustDyn(func() { js.Global().Set("lazyText", lazy.Text()) }) }

type Props struct{ Label string }

type shape interface{ Name() string }

type square struct{ n int }

func (s *square) Name() string { return "square" }

var kept shape = &square{2}

func title() string { return "count" }

func label(n int) string { return "n=" + strconv.Itoa(n) }

func Count(h *ui.Handle[Props]) ui.Render {
	n := 0
	return func() ui.Node {
		return ui.Button(ui.On("click", func(ctx context.Context, e dom.Event) {
			n++
			h.Update()
		}), ui.Text(h.Props().Label+" "+label(n)))
	}
}

func Other(h *ui.Handle[Props]) ui.Render {
	n := 0
	return func() ui.Node {
		return ui.Button(ui.On("click", func(ctx context.Context, e dom.Event) {
			n += 10
			h.Update()
		}), ui.Text(text.Shout(kept.Name())+" "+strconv.Itoa(n)))
	}
}

func Page(h *ui.Handle[Props]) ui.Render {
	return func() ui.Node {
		return ui.Div(ui.Component(Count, Props{Label: title()}), ui.Component(Other, Props{}))
	}
}

func main() {
	js.Global().Set("runs", js.Global().Get("runs").Int()+1)
	js.Global().Set("openLazy", js.FuncOf(func(js.Value, []js.Value) any { go open(); return nil }))
	root, _ := dom.ByID("root")
	ui.Mount(root, Page, Props{})
	<-make(chan int)
}
