// Each step makes edits, and waits until the page has them, without loading again.
const counts = () => all("button").map((b) => b.textContent).join(", ")
const click = async (i) => { all("button")[i].click(); await pause(0) }
const step = async (name, event, want, ...edits) => {
  const before = win().updates
  await edit(...edits)
  // With edits to several files, there can be a version with only some of them.
  await until(name, () => counts() === want && win().updates > before === (event === "updated") && problem().split("\n").filter(Boolean).length === (event === "errors: 1" ? 1 : 0))
  check(name + ", in the same document", sameDocument())
}
await open("/")
await until("the program", () => counts() !== "")
await click(0); await click(1); await click(1)
check("start", counts() === "count n=1, square! 20")
const M = "main.go", T = "text/text.go"
await step("a helper changes", "updated", "count n:1, square! 20", [M, '"n="', '"n:"'])
await step("a component changes, and keeps its state", "updated", "count n:1, square! 20", [M, "n++", "n += 2"])
await click(0)
await step("another component changes", "updated", "count n:3, square! 20", [M, "n += 10", "n += 5"])
await click(1)
await step("a function in another package", "updated", "count n:3, square?! 25", [T, "s + Mark", 's + "?" + Mark'])
await step("a new helper", "updated", "count n:3 (3), square?! 25", [M, "label(n))", 'label(n) + extra(n))'], [M, "func label", 'func extra(n int) string { return " (" + strconv.Itoa(half(n+4)) + ")" }\n\nfunc half(n int) int { return n / 2 }\n\nfunc label'])
await click(0)
await step("the new helper changes", "updated", "count n:5 [4], square?! 25", [M, '" ("', '" ["'], [M, '")" }', '"]" }'])
await step("a helper of the new helper changes", "updated", "count n:5 [3], square?! 25", [M, "return n / 2", "return n / 3"])
await step("a new export and constant", "updated", "count N:5 [3], square?! 25", [T, "func Shout", 'const Big = "N"\n\nfunc Upper(s string) string { return Big + s[1:] }\n\nfunc Shout'], [M, 'return "n:" +', 'return text.Upper("n:") +'])
await step("the new export changes", "updated", "count N5 [3], square?! 25", [T, "s[1:]", "s[2:]"])
await step("a method changes", "updated", "count N5 [3], Square?! 25", [M, 'return "square"', 'return "Square"'])
await step("a new method on a class", "updated", "count N5 [3], Square4?! 25", [M, "func (s *square) Name() string {", "func (s *square) area() int { return s.n * s.n }\n\nfunc (s *square) Name() string {"], [M, 'return "Square"', 'return "Square" + strconv.Itoa(s.area())'], [M, "type square", "type sized interface{ area() int }\n\ntype square"])
await step("new props", "updated", "total N5 [3], Square4?! 25", [M, '"count"', '"total"'])
await step("a mistake", "errors: 1", "total N5 [3], Square4?! 25", [M, "return n / 3", "return n / m"])
await step("the mistake is fixed", "updated", "total N5 [9], Square4?! 25", [M, "return n / m", "return n"])
await click(0); await click(1)
check("still works", counts() === "total N7 [11], Square4?! 30")
const L = "lazy/lazy.go", now = "total N7 [11], Square4?! 30"
await step("a package that is not loaded yet changes", "updated", now, [L, "lazy one", "lazy two"])
await step("it changes again, and needs a polyfill", "updated", now, [L, "return text", "return more(text)"], [L, "func Text", 'func more(s string) string { for range 2 / len(s[:1]) { s += "." }; return s }\n\nfunc Text'])
await until("it catches up when it is loaded", () => { win().openLazy(); return win().lazyText === "lazy two.." })
await step("it changes after it was loaded", "updated", now, [L, "lazy two", "lazy three"])
await until("it is up to date", () => { win().openLazy(); return win().lazyText === "lazy three.." })
await step("setup changes, so it starts again", "updated", "total N100 [104], Square4?! 30", [M, "n := 0", "n := 100"])
await click(0)
await step("the new version keeps its state too", "updated", "total=N102 [106], Square4?! 30", [M, 'Label+" "', 'Label+"="'])
await step("the root component changes", "updated", "total=N102 [106]", [M, ", ui.Component(Other, Props{})", ""])
check("main ran once", win().runs === 1)

mark()
await edit([M, "Label string }", "Label string; More int }"])
await until("a type changes, so the page loads again", () => !sameDocument() && counts() === "total=N100 [104]")
