//go:build !js

// Package dev is the contract between the development server and the server of an app that
// supports more than being started again. See process.Config.App in package
// pkg.termer.net/kwyte/process.
//
// An app needs nothing from this package. It has a package with a function Open that
// returns a Site and an error. A framework that wants something else from its apps has an
// adapter, which is a function like New.
//
// Package interpret always interprets the package of an adapter, so it should be small.
package dev

import (
	"io"
	"net/http"
)

// Site is an app that runs. If it has a method Close() error, that is called before the
// server stops.
type Site interface {
	// Handler returns the handler of the app. It can be called again for the same site,
	// when code changed.
	Handler() http.Handler
}

// Program is what an adapter returns. The adapter should have a type of its own as its result,
// and not this interface, because of the interpreter. It can also have this method:
//
//	// Load prepares the program. Another server may still run.
//	Load() error
//
// And this one, after which the server calls Handler again:
//
//	// Update applies changes to files, and reports whether there were any.
//	Update(files []string) (changed bool, err error)
//
// If one of their errors has a method List() []string, those are errors in the code of the
// app. For others from Update, the server starts again. If they have NeedsRebuild() bool,
// that says whether it also must be built.
type Program interface {
	// Open opens the app. It is called once.
	Open() error
	// Handler returns the handler of the app. manifest is an assets.Manifest as JSON.
	Handler(manifest []byte) (http.Handler, error)
	// Close closes the app.
	Close() error
}

// New is the default adapter.
func New[S Site](open func() (S, error)) *Opener[S] { return &Opener[S]{open: open} }

// Opener is a Program for a Site.
type Opener[S Site] struct {
	open func() (S, error)
	site S
}

// Open implements Program.
func (o *Opener[S]) Open() (err error) {
	o.site, err = o.open()
	return err
}

// Handler implements Program.
func (o *Opener[S]) Handler([]byte) (http.Handler, error) { return o.site.Handler(), nil }

// Close implements Program.
func (o *Opener[S]) Close() error {
	if c, ok := any(o.site).(io.Closer); ok {
		return c.Close()
	}
	return nil
}
