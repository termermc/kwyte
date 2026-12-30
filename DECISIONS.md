# Decisions to review

These were made while Kwyte was built, without asking. Each says what was chosen, why, and what else was possible. The ones at the top are the most expensive to change later.

## Worth a closer look

**`kwy/css` is gone, and apps import `kwyte/css`.** Nothing in it was about Kwy, and `styles` must know its import path to read CSS from source code. An alias in Kwy would not work, because the compiler for browsers removes the CSS by inlining that package. The cost is that Kwy apps import two modules.

**Kwy's API for builds changed.**

| Before | Now |
| --- | --- |
| `build.Assets(cfg)` | `kwyte.Build(ctx, build.New(cfg), options)` |
| `build.Develop`, `build.NewDevServer` | `kwyte.NewServer(build.New(cfg))`, or `kwyte.Main` for both |
| `build.Pages(…)`, `build.Shell(…)` | the fields `Pages` and `Shell` of `build.Config` |
| `kwy.Assets`, `kwy.LoadAssets` | `assets.Assets` and `assets.Load` in Kwyte |
| `App.ShellHandler` | removed, since the development server has the page |

`build.New` returns a `kwyte.Config`, so an app can add environments, and nothing of Kwyte is hidden. What is lost: a Go program can no longer serve its own pages and only get hot code for the browser from `build.Develop`. It has to run as an app, below the development server.

**Environments have one required method, and many optional interfaces.** The alternatives were one large interface, or a struct of hooks as in Vite. Optional interfaces are normal in Go, and an environment only mentions what it does. The cost is that a method with a wrong signature is ignored silently. `var _ kwyte.Handler = (*Env)(nil)` finds that.

**There are no plugins.** An environment can add requests, files, and builds, but cannot change what another one does, except through options such as `browser.Config.Output`. Vite's plugins are powerful because everything is one pipeline, which is not so here. It is easier to add hooks later than to remove them.

**A framework's adapter is named by a string**, `"pkg.termer.net/kwy/dev.New"`. The tool only generates code that calls it, and does not import it, so a function value would not help. Mistakes show when the server is compiled.

**`kwyte/yaegi` is a module of its own, and needs a local copy of Kwyte.** The interpreter must not be in the `go.mod` of an app. The module cache does not include nested modules, so `interpret` only works with a `replace` or a `go.work` for now. Once both are public, `go.work` can use a version of it instead.

## The development server

**Version skew.** New code for the browser goes out at once if it only replaces functions. If pages would have to load again, it waits until the server is ready too. So an error in the server also holds back such changes in the browser. The alternative was a page with new code and an old server.

**A page has everything about its versions.** The server keeps nothing about pages, so its restart does not matter to them. The states are in the header `Server-Timing`, the only one that scripts can read for the page itself, and that needs no change to HTML.

**Pages in the background disconnect**, and catch up when they are visible. Browsers allow six connections to a server, so the seventh tab would hang.

**The response to a form never loads again**, because that would send the form again. It logs that instead.

**The `Content-Security-Policy` of an app is changed** during development so that the script and `eval` work. The alternative was a page that silently does not update. A policy that would fail in production still fails, apart from these sources.

**Files are found by polling**, every 50 ms, or less often if that would need more than 5% of a CPU core. It works the same everywhere, including containers and network drives, without a dependency.

**Only files that something uses are watched**: Go files, what they embed, and `Watch`. A server that reads other files at the start must list them in `process.Config.Watch`.

**While there are errors, pages still get the last version that worked**, with the errors on top. If a server does not start, there is no last version, since its predecessor had to stop first.

**Every program of level 1 gets `PORT`.** `{port}` and `{addr}` in `Args` are for others. It is ready once it accepts connections.

## Styles and files

**A style must be in a package that also compiles outside of browsers**, even without a server, because a program collects the CSS. The error says so. `example/tasks` shows how small the cost is: its UI library has a file with stubs.

**Original names still work in production.** `/_app/logo.svg` answers next to `/_app/logo-x3k2a7qf.svg`, but is not cached forever. CSS in Go code needs that, because it cannot know the hash. Style sheets that are files have their URLs replaced.

**A build remembers its files** in `.build`, next to them. So it can remove old ones, and refuses to replace a file that it did not write. The directory can have other files too.

**The manifest is in the output by default**, since most servers embed it. It has the names of Go packages, so a site of only static files should use `-manifest -`.

**A directory for `command`'s files has their hash**, instead of each file. Bundlers write files that refer to each other by name.

## Names and small things

- `process.Config` has `App` and `Main`. If both are there, `App` is for development, and `Main` is what a build writes to `Binary`.
- The working directory is `.kwyte`, which ignores itself in Git. Kwy uses `.kwy`.
- The command line is only a function, `kwyte.Main`. There is no `kwyte` command, because it could not know an app's environments.
- `browser.Config.Refresh` is optional. Without it, a page loads again after each change.
- `example/tasks/ui` has hooks as in React. A component starts again if the code of its hooks changed, which is also React's rule.

## Hot reloading and esgo

**`hot` moved from esgo to Kwyte.** Decided together. It only used esgo's public API, and Kwyte already had its own watcher, connection, and error overlay. esgo has no code for development servers now. What is lost: hot reloading with only esgo. `browser` alone, without a server or styles, does that.

- `hot.Server` became `hot.Program`, which compiles when it is told to, and sends no events. `connect`, `showErrors`, and `load` of `client.js` are gone.
- Names in the output start with `$kwyte`. esgo uses names such as `$v` itself.
- esgo has the option `compiler.Config.Polyfills` for the path of its polyfills. The default is the constant `compiler.DefaultPolyfills`. Kwyte tells pages which path it is.
- `browser.Config.Compiler` is a `compiler.Config`. It replaces `browser.Config.Tags`. `Dir`, `Development`, and `Bundle` in it are errors, so that they are not ignored silently.
- `compiler.Config.Development` in esgo now describes what `hot` relies on, and a test there checks it. So a change to the compiler that breaks hot reloading should fail in esgo first.
- The scenario in Chrome is now `TestHot` in `browser`. It still uses the small framework in esgo's examples.

## Bugs that this found

- The interpreter started a server again after any change to a file with `//go:embed`, because it compared the directives of only one version.
- A panic in a goroutine of an interpreted server was only logged. It now ends the server, as it would in production.
- The watcher missed `//go:embed` inside of `var ( … )`.

## Known limits

- If the development server is killed with `kill -9`, a program of level 1 keeps running. Those of level 2 and 3 notice, and stop.
- Two development servers of the same app need different `Config.Work` directories.
- There is no option to let other origins use the development server, for example for a page on another port.
- The options of `kwy.Handler`, such as `MaxForm`, are still the defaults with `kwy dev`.
- It was only tested on Linux, and with Chrome.
- Times for large apps in Kwy's design are from before it used Kwyte. They were not measured again.
- `encoding/json` is an error in code for browsers, because esgo only allows `encoding/json/v2` by default. `browser.Config.Compiler.JSONv1` enables it.
