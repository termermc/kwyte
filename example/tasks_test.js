const app = "app/app.go"
const rows = () => all("li").map((el) => el.textContent).join()
const type = (value) => {
  $("input").value = value
  $("input").dispatchEvent(new (win().Event)("input", { bubbles: true }))
}
await open("/")
await until("the app", () => rows() === "Write a framework,Write an app" && doc().title === "1 left")
await until("styles", () => style(".task", "borderLeftWidth") === "3px" && style(".done", "opacity") === "0.5")
button("Clicked").click()
await until("state", () => button("Clicked 1"))
type("Sleep")
await until("an input", () => $("input").value === "Sleep")
button("Add").click()
await until("a new task", () => rows() === "Write a framework,Write an app,Sleep" && $("input").value === "" && doc().title === "2 left")
all("li")[1].click()
await until("a change", () => all(".done").length === 2 && text("p") === "1 left")
if (!production) {
  type("typed")
  $("input").focus()

  // The code of components and of what they call changes, and all state stays.
  await edit([app, `"Clicked "`, `"Pressed "`], [app, `ui.Text(p.Task.Text)`, `ui.Text("* " + p.Task.Text)`])
  await until("components change", () => button("Pressed 1") && rows() === "* Write a framework,* Write an app,* Sleep")
  await edit([app, `+ " left"`, `+ " open"`])
  await until("effects run again", () => doc().title === "1 open")
  await edit([app, "setN(n + 1)", "setN(double(n))"], [app, "// Counter counts", "func double(n int) int { return n * 2 }\n\n// Counter counts"])
  await until("new functions", () => { button("Pressed").click(); return button("Pressed 4") || button("Pressed 8") })
  check("state stays", $("input").value === "typed" && doc().activeElement === $("input") && all(".done").length === 2 && sameDocument())

  // Styles, whose code the server never runs.
  await edit([app, "border-left: 3px", "border-left: 5px"])
  await until("styles change", () => style(".task", "borderLeftWidth") === "5px")
  await edit([app, `var (\n\tpage`, `var (\n\tred = css.Class("red", "color: rgb(200, 0, 0)")\n\tpage`], [app, `ui.El("p", ui.Text`, `ui.El("p", ui.Class(red), ui.Text`])
  await until("new styles", () => style("p", "color") === "rgb(200, 0, 0)")
  check("state stays", $("input").value === "typed" && sameDocument())

  // Other hooks start a component again, but only that one.
  await edit([app, "ui.UseState(0)", "ui.UseState(100)"])
  await until("a component starts again", () => button("Pressed 100"))
  check("others do not", $("input").value === "typed" && sameDocument())

  // Mistakes.
  await edit([app, `"Pressed "`, `missing + "Pressed "`])
  await until("errors are shown", () => problem().includes("undefined: missing") && problem().includes("app.go:"))
  check("on the same page", $("input").value === "typed" && sameDocument())
  await edit([app, `missing + "Pressed "`, `"Pushed "`])
  await until("and removed", () => !problem() && button("Pushed 100"))
  check("state stays", $("input").value === "typed" && sameDocument())

  // Values of the old type are on the page, so it cannot stay.
  await edit([app, "type Task struct {", "type Task struct {\n	Late bool"], [app, `{1, "Write a framework", true}, {2, "Write an app", false}`, `{ID: 1, Text: "Write a framework", Done: true}, {ID: 2, Text: "Write an app"}`])
  await until("a type changes", () => !sameDocument() && button("Pushed 100") && !button("Pushed 100").disabled && $("input").value === "")
  mark()
  await edit(["index.html", "<title>Tasks", "<title>Chores"], ["index.html", `<div id="root">`, `<hr><div id="root">`])
  await until("the page changes", () => !sameDocument() && $("hr") && button("Pushed"))
  mark()
  await edit(["public/logo.svg", "teal", "navy"])
  await until("a file changes", () => !sameDocument() && button("Pushed"))

  // A page that loads while there is a mistake has the last version that worked.
  mark()
  await edit([app, `"Pushed "`, `missing + "Pushed "`])
  await until("errors", () => problem().includes("undefined: missing"))
  await open("/")
  await until("a new page has the last version, and errors", () => button("Pushed 100") && problem().includes("undefined: missing"))
  await edit([app, `missing + "Pushed "`, `"Hit "`])
  await until("and it goes on", () => button("Hit 100") && !problem())
  check("on the same page", sameDocument())

  // Routes are up to the app.
  await open("/some/route")
  await until("other paths", () => button("Hit 100"))
}
