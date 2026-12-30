const app = "app/app.go"
await open("/")
await until("styles", () => style("body", "maxWidth") === "640px" && style(".note", "borderLeftWidth") === "3px")
await until("static files", () => $("img").naturalWidth > 0)
check("missing files", (await fetch("/_app/other.svg")).status === 404 && (await fetch("/_app/.hidden")).status === 404)

// The server keeps its state if it is interpreted.
$("input").value = "Sleep"
button("Add").click()
await until("a note", () => all(".note").at(-1)?.textContent === "Sleep" && doc().readyState === "complete" && !sameDocument())
mark()
await edit([app, `"Notes ("`, `"My notes ("`])
await until("the server changes", () => /^\s*My notes/.test(text("h1") ?? "") && !sameDocument())
check("its state", text("h1").trim() === (mode === "interpret" ? "My notes (2)" : "My notes (1)"))

mark()
// Styles change without anything else.
$("input").value = "typed"
await edit(["public/site.css", "h1 {", "h1 { color: rgb(1, 2, 3);"])
await until("a style sheet changes", () => style("h1", "color") === "rgb(1, 2, 3)")
await edit([app, "border-left: 3px", "border-left: 5px"])
await until("so do Go styles", () => style(".note", "borderLeftWidth") === "5px")
await edit([app, "border-left: 5px", "border-left: 6px }"])
await until("mistakes are shown", () => problem().match(/app\.go:\d+: css: note: there is a } without a {/))
check("with the last good styles", style(".note", "borderLeftWidth") === "5px")
await edit([app, "border-left: 6px }", "border-left: 7px"])
await until("and fixed", () => style(".note", "borderLeftWidth") === "7px" && !problem())
await until("the old sheets are gone", () => all("link[rel=stylesheet]").length === 2)
check("the page stays", sameDocument() && $("input").value === "typed")


await edit(["app/templates/home.html", "</form>", "</form><footer>The end</footer>"])
await until("an embedded file changes", () => text("footer") === "The end")
await until("the server has the new styles", () => style(".note", "borderLeftWidth") === "7px")

// Mistakes.
mark()
await edit([app, "return \"My notes (\"", "return missing + \"My notes (\""])
await until("errors are shown", () => problem().includes("undefined: missing") && problem().includes("app.go"))
check("on the same page", sameDocument())
check("the old server still answers", (await (await fetch("/")).text()).includes("My notes (1)"))
await edit([app, "return missing + ", "return "])
await until("and removed", () => !problem())

await edit([app, "(*Site, error) {", "(*Site, error) {\n\tif true { return nil, http.ErrServerClosed }"])
await until("a server that does not start says why", () => problem().includes("http: Server closed"))
await open("/")
await until("also on new pages", () => problem().includes("http: Server closed"))
await edit([app, "\n\tif true { return nil, http.ErrServerClosed }", ""])
await until("which load again", () => text("h1")?.includes("My notes") && !problem() && !sameDocument())

// The response to a form stays, because it cannot be loaded again.
mark()
$("input").value = " "
button("Add").click()
await until("a problem", () => $("[role=alert]") && doc().readyState === "complete")
mark()
await edit([app, "My notes (", "Our notes ("])
await until("the server follows", async () => (await (await fetch("/")).text()).includes("Our notes ("))
await pause(200)
check("the page stays", sameDocument() && $("[role=alert]"))

// A program that crashes.
await open("/")
await edit([app, "text := strings.TrimSpace(r.FormValue(\"text\"))", "text := strings.TrimSpace(r.FormValue(\"text\"))\n\tif text == \"crash\" { go func() { panic(\"too bad\") }() }"], [app, "Our notes", "Bad notes"])
await until("the server is ready", () => text("h1")?.includes("Bad notes") && !sameDocument() && doc().readyState === "complete")
mark()
$("input").value = "crash"
button("Add").click()
await until("the page has its output", () => problem().includes("too bad"))
await edit([app, "Bad notes", "Notes"])
await until("it starts again after a change", () => !problem() && text("h1")?.includes("Notes"))
