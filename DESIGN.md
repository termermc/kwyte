# Kwyte design

Kwyte is a foundation for web frameworks in Go. It gives them what Vite gives frameworks in JavaScript: a development server that applies changes to open pages, and production builds. [Kwy](https://github.com/termermc/kwy) is one of those frameworks.

[DECISIONS.md](DECISIONS.md) has the reasons for choices that could have gone another way.

## Goals

- Someone can write a framework with its own semantics, and get hot reloading, server reloading, styles, assets, and error messages without writing them again.
- An app without a framework can use it too. A server that only renders HTML needs a file of ten lines.
- Each part is optional. A server that only renders HTML never compiles anything for the browser.
- Nothing for development ends up in production.

**Kwyte knows about programs, files, versions, and pages.** It does not know what a component, route, or island is, or how anything is rendered. If a feature needs one of those words, it belongs in a framework.

It is not a port of Vite. Vite transforms all code in one pipeline, because its environments all run JavaScript. Here, [esgo](https://github.com/termermc/esgo) compiles code for browsers and `go build` compiles servers. What they share is source files, the time at which changes apply, errors, and the connection to the page, so that is what Kwyte coordinates.

## Layers

| Layer | Owns |
| --- | --- |
| esgo | The compiler and bundler. It describes what changed between two versions of a program, but does nothing with that. |
| Kwyte | Watching files, environments, server processes, the connection to pages, errors, styles, static files, builds |
| A framework | Components, rendering, routes, how a page refreshes, generated entry packages, its command |

## Packages

For the tool, which only runs on the developer's computer:

| Package | Contents |
| --- | --- |
| `kwyte` | `Config`, the interface `Environment`, the development server, `Build`, and `Main`, which is a command line for both |
| `kwyte/process` | An environment for a server: builds, runs, replaces, and proxies it |
| `kwyte/interpret` | Lets `process` change functions of a running server with an interpreter |
| `kwyte/browser` | An environment for programs that esgo compiles for browsers |
| `kwyte/hot` | How to change such a program while it runs |
| `kwyte/styles` | An environment for the CSS of `kwyte/css`, which changes without building anything |
| `kwyte/static` | An environment for a directory of files, and one for HTML pages of apps without a server |
| `kwyte/command` | An environment for anything that another program builds, such as esbuild |

For the app, in production too. These are small, and only import the standard library:

| Package | Contents |
| --- | --- |
| `kwyte/assets` | URLs of what a build wrote, and a handler for it. During development the URLs are those of the tool. |
| `kwyte/css` | Styles as Go variables |
| `kwyte/dev` | The contract between `process` and a server that supports more than restarting |

`kwyte/yaegi` is a module of its own with the interpreter. Neither Kwyte nor the app needs it in `go.mod`.

## Configuration

There is no configuration file. A tool is a small Go program, because Go cannot load code from a configuration file. A framework ships such a program, and an app that needs something else writes its own:

```go
func main() {
	kwyte.Main(kwyte.Config{Environments: []kwyte.Environment{
		static.New(static.Config{Dir: "public"}),
		styles.New(styles.Config{}),
		process.New(process.Config{Main: "."}),
	}})
}
```

`go run ./tool dev` serves the app, and `go run ./tool build` builds it.

## Environments

An environment is a part of an app that is built in its own way or runs in its own place: the server, the program in the browser, a program in a sandboxed frame, or a directory of files. *Development* and *production* are not environments but modes, and each environment supports both.

Only two methods are required:

```go
type Environment interface {
	Name() string
	// Update makes the environment match the source code.
	Update(ctx context.Context, c Change) error
}
```

Everything else is an optional interface, as in `net/http` and `io`:

| Interface | For |
| --- | --- |
| `Starter` | Getting the `Host`, which has what Kwyte offers to environments |
| `Filter` | Ignoring files that do not matter |
| `Claimer` | Applying some changes completely, so that no other environment sees them |
| `Handler` | Answering requests, as middleware |
| `Follower` | A state that open pages follow |
| `Committer` | Holding something back until all environments are up to date |
| `Observer` | Finding out what is in a server that was just built |
| `Describer` | Telling servers about entries and paths |
| `Builder` | Production builds |

Their order in `Config` is the order in which they see changes and requests. One that answers everything, such as a server, is last.

### Changes

One watcher finds changes, by polling. It watches Go files, the files that they embed, and `go.mod`, in all modules that are not from the module cache, and what environments ask for.

Each environment works on a change independently, so the page has new code for the browser before a new server is built. If another change comes meanwhile, the context of `Update` is canceled, and the next `Change` has the files of both. A `Change` has everything since the last `Update` that succeeded, so an environment does not have to remember what it missed.

An `Update` that returns an error leaves the old version in place. Pages show the error until it is fixed.

### Version skew

Code for the browser is usually ready first. If its types changed, and the page loaded it at once, it would get HTML and data from a server that does not know those types yet.

- Changes that apply to a running page go out immediately. They only replace functions.
- Changes that need the page to load again wait until every environment is up to date. Pages that load meanwhile also get the old version.

`Committer` is how environments do that. After all of them have succeeded, Kwyte calls their `Commit`.

## Pages

A page has a *state* for each environment that it follows, which is an opaque string. That is the whole protocol:

- HTML responses have the states that were current when a program started to answer, in the header `Server-Timing`, which scripts can read.
- The page connects to `/_app/@kwyte/events` with its states. When one of them is not current anymore, it gets the new one, and whatever the environment says is needed to get there.
- Errors come the same way.

The server keeps nothing about a page, so a page can connect again at any time, and catches up. Pages in the background disconnect, because browsers only allow six connections to a server with HTTP/1.1.

Kwyte adds one script to HTML pages. By default it swaps style sheets and reloads the page for everything else. A framework can do better:

```js
import { follow } from "/_app/@kwyte/client.js"
follow("server", { changed: () => refreshThePageInPlace() })
```

`Config.Script` replaces the script, and `NoScript` leaves it out, for a framework whose pages already load one.

Some environments only matter to pages that say so. `browser` is one: a page follows it once it has loaded a program, with the version of that program.

## Servers

`process` supports three levels, and each needs more from the app:

1. **Any program** that listens on the port in `PORT`, or in a flag. It is built and started again after each change. Nothing in the app mentions Kwyte.
2. **A package with `Open`**, which returns a site. Kwyte generates `main`. The new program is loaded before the old one stops, open requests finish, and an error from `Open` is on the page.
3. **The same with `interpret`**. A change to a function applies in milliseconds, and the server keeps its state.

Level 2 and 3 use the same contract, so an app that supports one supports the other:

```go
func Open() (*Site, error)              // opens the database, and has the state
func (s *Site) Handler() http.Handler   // called again after each change
func (s *Site) Close() error            // optional
```

A framework can have another contract. `Config.Adapter` names a function that turns the app's `Open` into a `dev.Program`, such as `pkg.termer.net/kwy/dev.New`.

The old server answers until the new one is built. It stops before the new one opens, because both could need the same database file or port. Requests wait only then.

A change to files that are not part of the server, such as those only for browsers, does not build it.

## Browser programs

`browser` compiles *entries* with esgo: packages that exist, or that a framework generates from what it finds in the code, such as one for each island.

`Config.Refresh` names a Go function that renders the page again after functions were replaced, such as `pkg.termer.net/esgo/example/ui.Refresh`. It gets two functions from package `hot`: one finds the newest version of a function, and the other says whether a component must start again. That is all a framework needs for components that keep their state. For more control, `Config.Start` is a script that starts entries itself.

There can be several, with different names, for programs that run apart from each other.

HTML does not have the version of the code. Each entry has a small script that chooses it, so that all modules of a page have the same one, also those that load later.

`Config.Compiler` is the configuration of esgo, for build tags, packages from elsewhere, and so on. The environment sets what it must decide itself, such as `Development`.

### Hot reloading

Package `hot` knows how to change a program that runs, and `browser` connects it to pages:

- `Output` and `Plan` describe how to update a program. `Output` is a `Config.Output` that registers a function for each module, which calls `eval` inside it, so that new functions see the module's existing variables. `Plan` turns two results into a list of new declarations, or reasons to reload the page.
- `client.js` applies updates in a browser.
- `Program` compiles, keeps the versions that pages can have, and serves their modules. Every version has its own URLs, so a page never mixes versions.

It only uses the public API of esgo, and what `compiler.Config.Development` promises about the form of the code. Names that it adds start with `$kwyte`.

`hot` does not know about any framework. After an update, it calls a function that the page provides, with two functions: `latest` returns the newest version of a function, and `stale` reports whether a function must be called again, given what it returned before. A `Refresh` function uses them to restart stale components, and to render the others again with their state.

What can be updated:

| Change | Result |
| --- | --- |
| Functions and methods, including new ones | Replaced |
| New constants, types, and uses of packages that are already loaded | Added |
| Existing constants, types, and variables, or new variables | Reload |
| `main`, `init`, and other code that runs at the start | Reload |
| Packages that are not part of the program yet | Reload |
| New functions of a dynamic package, when code outside of it starts using them | Reload |

Updates are compared to the last version that the page applied, so that a component does not restart again when something else changes. Names that the page did not have when it loaded are passed into the scope of later updates.

An edited component keeps its state if only the function that it returns changed. This works for any function that returns a function literal, so `hot` does not need to know what a component is. `Output` wraps those literals:

```js
return $kwyteKeep("Counter", 0, "3k9x…", () => { … }, ($kwyteCode, $kwyteValue) => eval($kwyteCode))
```

The wrapper always calls the newest version, which `eval` creates among the variables of the old one. The third argument is a hash of the code around the literals. If that changed, the old variables may not fit anymore, so the result is stale and the component starts again. The hash is of the JavaScript, so comments and formatting do not matter, but a variable that now needs to be boxed does. The wrapper takes about 0.2 µs to create and 10 ns per call.

[Remix](https://github.com/remix-run/remix/tree/main/packages/component-hmr) splits components in the same way. It runs the whole module again, so it has to rewrite how new render functions refer to old variables. We do not, because of `eval`, and variables of the package keep their values too. The cost is that a page's content security policy must allow `eval` in development.

A dynamic package that is loaded after an update catches up before it is used. For this, `Output` adds a line to the end of each module, which waits for the changes that it missed.

Known limits:

- Code that kept an old function, such as an event listener added outside of a framework or a function stored in a variable, keeps running the old version. `latest` can find the new one.
- Goroutines that are already running finish with the old code.
- A component loses its state if its setup changed, including functions that are declared there, such as event handlers outside of the render function.
- In source maps, columns are slightly off on the line where a wrapped literal starts.

## Writing a framework

What a framework has to add depends on what it is:

| Framework | Needs | See |
| --- | --- | --- |
| Renders HTML on a server | Nothing. An adapter, if its apps have another form than `dev.Site`. | `example/notes` |
| Renders in the browser | `Refresh`, which renders again | `example/tasks` |
| Both, with islands | `Find` for the islands, an adapter, and a script that loads the server's content again in place | Kwy, in `build` and `dev` |

It then has a function that returns a `kwyte.Config`, and maybe a command that calls it.

## Styles

`css` has styles as Go variables. The compiled program collects them, so there is no build step, and code for browsers only has the names of classes.

During development, `styles` reads the CSS from the source code. An edit replaces one style sheet on open pages after some milliseconds, and nothing is built. It *claims* that change. CSS that uses constants is only known to a program, so it follows with the next server, or with a small program that `styles` runs if there is no server.

An app without a server has no such program, so `Config.Packages` says which packages have styles. A tool that imports them itself sets `Config.Rules` instead.

Plain style sheets are static files. They are swapped in place too.

## Builds

`kwyte.Build` runs the same environments in order. Each writes files with hashed names, and adds them to a manifest. The server embeds the output, or reads it from a directory, and `assets` finds everything by its original name.

```
dist/
	manifest.json
	_app/logo-x3k2a7qf.svg
	_app/main-b2k4m7qa.js
	index.html              only for apps without a server
```

## Not planned

- A pipeline for transforming source code. Generators write ordinary Go files, so that editors see the same code.
- npm. `command` can run a tool that knows it.
- A format for configuration.
