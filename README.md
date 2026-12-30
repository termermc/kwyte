# kwyte

A foundation for wonderful Go fullstack frameworks.

Kwyte gives a framework, or an app without one:

- a development server that changes open pages and running servers when the code does
- code for the browser in Go, compiled by [esgo](https://github.com/termermc/esgo), that changes in place
- styles in Go code, static files with hashed names, and errors on the page
- production builds

It does not know what a component or a route is. That is up to you. [Kwy](https://github.com/termermc/kwy) is a framework that uses it.

**It is new, and its API will change.**

## A server

Any program that listens on `PORT` works. A small tool next to it says what the app consists of:

```go
package main

import (
	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/process"
	"pkg.termer.net/kwyte/static"
	"pkg.termer.net/kwyte/styles"
)

func main() {
	kwyte.Main(kwyte.Config{Environments: []kwyte.Environment{
		static.New(static.Config{Dir: "public"}),
		styles.New(styles.Config{}),
		process.New(process.Config{Main: "."}),
	}})
}
```

```
go run ./tool dev
go run ./tool build
```

A server that has a function `Open` instead can change while it runs, and keep its state. See [`example/notes`](example/notes).

## An app in the browser

```go
kwyte.Main(kwyte.Config{Environments: []kwyte.Environment{
	static.New(static.Config{Dir: "public"}),
	styles.New(styles.Config{Packages: []string{"./app"}}),
	browser.New(browser.Config{
		Entries: []browser.Entry{{Name: "main", Package: "."}},
		Refresh: "example.com/app/ui.Refresh",
	}),
	static.NewPage(static.PageConfig{File: "index.html"}),
}})
```

[`example/tasks`](example/tasks) has all of it, including a small framework in the style of React whose components keep their state when their code changes. What that needs is one function, `Refresh`.

## More

- [DESIGN.md](DESIGN.md) says how it works, and how to write an environment.
- [DECISIONS.md](DECISIONS.md) has choices that could have gone another way.

The tests need Node and Chrome.
