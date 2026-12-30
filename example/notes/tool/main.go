// Command tool develops and builds the notes. Run it from the directory of the app:
//
//	cd example/notes
//	go run ./tool dev
//	go run ./tool build -out app/dist
package main

import (
	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/interpret"
	"pkg.termer.net/kwyte/process"
	"pkg.termer.net/kwyte/static"
	"pkg.termer.net/kwyte/styles"
)

func main() {
	kwyte.Main(kwyte.Config{Environments: []kwyte.Environment{
		static.New(static.Config{Dir: "public"}),
		styles.New(styles.Config{}),
		process.New(process.Config{
			App:    "./app",
			Runner: interpret.New(interpret.Config{}), // remove this to compile everything
			Main:   ".",
			Binary: "notes",
		}),
	}})
}
