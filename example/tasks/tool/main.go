// Command tool develops and builds the tasks. Run it from the directory of the app:
//
//	cd example/tasks
//	go run ./tool dev
//	go run ./tool build
//
// The output in dist only has static files.
package main

import (
	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/browser"
	"pkg.termer.net/kwyte/static"
	"pkg.termer.net/kwyte/style"
)

func main() {
	kwyte.Main(kwyte.Config{Environments: []kwyte.Environment{
		static.New(static.Config{Dir: "public"}),
		style.New(style.Config{Packages: []string{"./app"}}),
		browser.New(browser.Config{
			Entries: []browser.Entry{{Name: "main", Package: "."}},
			Refresh: "pkg.termer.net/kwyte/example/tasks/ui.Refresh",
		}),
		static.NewPage(static.PageConfig{File: "index.html"}),
	}})
}
