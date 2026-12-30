//go:build !js

// Package serve runs a dev.Program. Only generated code uses it.
package serve

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"pkg.termer.net/kwyte/css"
	"pkg.termer.net/kwyte/dev"
	"pkg.termer.net/kwyte/internal/control"
)

// stopTime is how long requests get to finish.
const stopTime = 500 * time.Millisecond

// Run runs a program until the development server stops it.
func Run(p dev.Program) {
	if err := run(p); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(p dev.Program) error {
	s := control.Load()
	if s == nil || s.Control == "" {
		return errors.New("this program only works with a development server")
	}
	conn, err := net.Dial("tcp", s.Control)
	if err != nil {
		return err
	}
	commands := make(chan control.Command)
	stopped := make(chan struct{})
	go func() {
		d := jsontext.NewDecoder(conn)
		for {
			var c control.Command
			if json.UnmarshalDecode(d, &c) != nil {
				break
			}
			commands <- c
		}
		close(stopped)
		// The app may still be opening, or something may keep the server from stopping.
		time.Sleep(4 * stopTime)
		os.Exit(1)
	}()
	replies := jsontext.NewEncoder(conn)

	first := control.Reply{Token: s.Token}
	if p, ok := p.(interface{ Load() error }); ok {
		if err := p.Load(); err != nil {
			if first.Errors = list(err); first.Errors == nil {
				first.Unsupported = err.Error()
			}
		}
	}
	if err := json.MarshalEncode(replies, first); err != nil {
		return err
	}
	var c control.Command
	select {
	case c = <-commands:
	case <-stopped:
		return nil
	}
	control.SetManifest(c.Manifest)
	if err := p.Open(); err != nil {
		return err
	}
	h, err := p.Handler(c.Manifest)
	if err != nil {
		return err
	}
	var handler atomic.Pointer[http.Handler]
	handler.Store(&h)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+control.StylesPath && r.Header.Get("X-Token") == s.Token {
			json.MarshalWrite(w, css.Rules())
			return
		}
		(*handler.Load()).ServeHTTP(w, r)
	})}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	if err := json.MarshalEncode(replies, control.Reply{Addr: listener.Addr().String()}); err != nil {
		return err
	}
	for {
		select {
		case err := <-failed:
			return err
		case c := <-commands:
			r, h := update(p, c)
			if h != nil {
				handler.Store(&h)
			}
			if err := json.MarshalEncode(replies, r); err != nil {
				return err
			}
			continue
		case <-stopped:
		}
		break
	}
	ctx, cancel := context.WithTimeout(context.Background(), stopTime)
	defer cancel()
	server.Shutdown(ctx)
	if err := p.Close(); err != nil {
		log.Print(err)
	}
	return nil
}

// update applies a command to a running program. The handler is nil if it stays the same.
func update(p dev.Program, c control.Command) (control.Reply, http.Handler) {
	u, ok := p.(interface{ Update([]string) (bool, error) })
	if !ok {
		return control.Reply{Restart: "it is compiled", Rebuild: true}, nil
	}
	changed, err := u.Update(c.Files)
	if err != nil {
		if errs := list(err); errs != nil {
			return control.Reply{Errors: errs}, nil
		}
		e, ok := err.(interface{ NeedsRebuild() bool })
		return control.Reply{Restart: err.Error(), Rebuild: !ok || e.NeedsRebuild()}, nil
	}
	control.SetManifest(c.Manifest)
	h, err := p.Handler(c.Manifest)
	if err != nil {
		return control.Reply{Restart: err.Error()}, nil // the new server shows the error
	}
	return control.Reply{Changed: changed}, h
}

func list(err error) []string {
	if e, ok := err.(interface{ List() []string }); ok {
		return e.List()
	}
	return nil
}
