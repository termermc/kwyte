// Command tasks is an app that only runs in the browser. See tool.
package main

import (
	"pkg.termer.net/kwyte/example/tasks/app"
	"pkg.termer.net/kwyte/example/tasks/ui"
)

func main() {
	ui.Render("root", ui.C(app.App, app.Props{Title: "Tasks"}))
}
