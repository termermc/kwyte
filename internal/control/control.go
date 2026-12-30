// Package control is how the development server and the server of an app talk to each
// other.
//
// The app's server gets Settings in its environment. If they have an address, it connects
// to it, and both send lines of JSON. First the server prepares what it can while another
// one may still run, and then a Command tells it to open the app. After that there is one
// for each change. The server stops when the connection ends.
package control

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"sync"
	"sync/atomic"
)

// Variable is the name of the environment variable that has the Settings, as JSON.
const Variable = "KWYTE_DEV"

// Settings is what a server knows when it starts.
type Settings struct {
	Control string `json:",omitempty"` // the address that the server connects to
	Token   string `json:",omitempty"` // what the server must send first
	// Manifest describes the assets, which the development server serves itself. With
	// Control, it is in the first Command instead.
	Manifest jsontext.Value `json:",omitempty"`
}

// Command is a message to the server.
type Command struct {
	Manifest jsontext.Value
	// Files are the paths of files that may have changed since the server was loaded, or
	// nil for the first message, which opens the app.
	Files []string
}

// Reply is a message from the server. There is one when it is ready to open the app, and
// one for each Command.
type Reply struct {
	Token string `json:",omitempty"` // only in the first one
	Addr  string `json:",omitempty"` // of the app, once it is open

	Changed bool     // whether the update changed the app
	Errors  []string `json:",omitzero"` // in the code of the app; nothing changed, or not all of it
	// Restart is why only another server can do what the command wants. If Rebuild is not
	// set, the same program can do it.
	Restart string
	Rebuild bool
	// Unsupported is why no server of this kind can run the app.
	Unsupported string
}

// StylesPath is where a server has the rules of package css during development, after the
// path of the assets.
const StylesPath = "@rules"

var load = sync.OnceValue(func() *Settings {
	text, ok := os.LookupEnv(Variable)
	if !ok {
		return nil
	}
	os.Unsetenv(Variable) // other programs must not get it
	s := &Settings{}
	if json.Unmarshal([]byte(text), s) != nil {
		return nil
	}
	SetManifest(s.Manifest)
	return s
})

// Load returns the settings, or nil if this is not a development server's child.
func Load() *Settings { return load() }

var manifest atomic.Pointer[[]byte]

// SetManifest sets what Manifest returns.
func SetManifest(data []byte) { manifest.Store(&data) }

// Manifest returns the current manifest, or nil if there is none.
func Manifest() []byte {
	if p := manifest.Load(); p != nil {
		return *p
	}
	return nil
}
