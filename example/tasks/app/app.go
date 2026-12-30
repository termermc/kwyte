// Package app has the components of the example.
package app

import (
	"strconv"

	"pkg.termer.net/kwyte/css"
	"pkg.termer.net/kwyte/example/tasks/ui"
)

var (
	page = css.Class("page", `
		max-width: 32rem;
		margin: 2rem auto;
		font-family: sans-serif;
	`)
	list = css.Class("list", `padding: 0; list-style: none`)
	task = css.Class("task", `
		padding: 0.5rem;
		border-left: 0.25rem solid teal;
		&.done {
			opacity: 0.5; text-decoration: line-through
		}
	`)
)

// Task is something to do.
type Task struct {
	ID   int
	Text string
	Done bool
}

// Props are the props of App.
type Props struct{ Title string }

// App is the whole page.
func App(p Props) ui.Node {
	tasks, setTasks := ui.UseState([]Task{{1, "Write a framework", true}, {2, "Write an app", false}})
	text, setText := ui.UseState("")
	left := 0
	items := []ui.Item{ui.Class(list)}
	for i, t := range tasks {
		if !t.Done {
			left++
		}
		items = append(items, ui.C(Row, RowProps{t, func() {
			next := append([]Task{}, tasks...)
			next[i].Done = !next[i].Done
			setTasks(next)
		}}, ui.Key(strconv.Itoa(t.ID))))
	}
	title := strconv.Itoa(left) + " left"
	ui.UseEffect(func() func() {
		setTitle(title)
		return nil
	}, title)
	return ui.El("main", ui.Class(page),
		ui.El("h1", ui.Text(p.Title)),
		ui.El("ul", items...),
		ui.El("form",
			ui.On{Name: "submit", F: func(e ui.Event) {
				e.Call("preventDefault")
				if text != "" {
					setTasks(append(tasks[:len(tasks):len(tasks)], Task{ID: len(tasks) + 1, Text: text}))
					setText("")
				}
			}},
			ui.El("input", ui.Attr{Name: "value", Value: text}, ui.Attr{Name: "aria-label", Value: "New task"},
				ui.On{Name: "input", F: func(e ui.Event) { setText(e.Get("target").Get("value").String()) }}),
			ui.El("button", ui.Text("Add")),
		),
		ui.El("p", ui.Text(title)),
		ui.C(Counter, struct{}{}),
	)
}

// RowProps are the props of Row.
type RowProps struct {
	Task   Task
	Toggle func()
}

// Row shows a task.
func Row(p RowProps) ui.Node {
	class := task
	if p.Task.Done {
		class += " done"
	}
	return ui.El("li", ui.Class(class), ui.On{Name: "click", F: func(ui.Event) { p.Toggle() }}, ui.Text(p.Task.Text))
}

// Counter counts clicks.
func Counter(struct{}) ui.Node {
	n, setN := ui.UseState(0)
	return ui.El("button", ui.On{Name: "click", F: func(ui.Event) { setN(n + 1) }}, ui.Text("Clicked "+strconv.Itoa(n)))
}
