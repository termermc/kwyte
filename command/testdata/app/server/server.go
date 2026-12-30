// Package server is a server whose build can take longer than that of the client.
package server

import (
	"html/template"
	"net/http"

	"pkg.termer.net/kwyte/assets"

	"example.com/app/shared"
)

// Site is the server.
type Site struct{ files *assets.Assets }

// Open opens it.
func Open() (*Site, error) {
	files, err := assets.Load(nil, "")
	return &Site{files}, err
}

// Handler returns a page.
func (s *Site) Handler() http.Handler {
	page := template.Must(template.New("").Funcs(s.files.Funcs()).Parse(`<!doctype html>
<head><title>x</title>{{styles}}{{script "client"}}{{script "frame"}}{{script "node"}}</head>
<body data-text="{{.Text}}"><p id="server">{{.Version}}</p><p id="client"></p><p id="frame"></p><p id="node" data-file="{{asset "data.txt"}}"></p><button></button></body>`))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page.Execute(w, map[string]any{"Version": shared.Version, "Text": shared.Reply{Text: "hello"}.Text})
	})
}
