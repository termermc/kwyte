// Command notes serves the notes in production. It embeds the output of a build.
package main

import (
	"cmp"
	"log"
	"net/http"
	"os"

	"pkg.termer.net/kwyte/example/notes/app"
)

func main() {
	site, err := app.Open()
	if err != nil {
		log.Fatal(err)
	}
	addr := "localhost:" + cmp.Or(os.Getenv("PORT"), "8080")
	log.Printf("http://%s", addr)
	log.Fatal(http.ListenAndServe(addr, site.Handler()))
}
