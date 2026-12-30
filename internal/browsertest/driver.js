// Runs in a page that has the app in an iframe, so a full load is visible.
const lines = []
const frame = document.createElement("iframe")
frame.style = "width: 800px; height: 600px"
document.body.append(frame)
const errors = []
const win = () => frame.contentWindow
const doc = () => frame.contentDocument
const $ = (selector) => doc().querySelector(selector)
const all = (selector) => [...doc().querySelectorAll(selector)]
const text = (selector) => $(selector)?.textContent
const button = (label) => all("button").find((b) => b.textContent.startsWith(label))
const style = (selector, name) => win().getComputedStyle($(selector))[name]
const pause = (ms) => new Promise((r) => setTimeout(r, ms))
const problem = () => text("#kwyte-errors") ?? ""

const until = async (name, f) => {
  const end = Date.now() + 15000
  for (;;) {
    let value
    try { value = await f() } catch { value = undefined }
    if (value) { lines.push("ok " + name); return value }
    if (Date.now() > end) throw new Error("timeout: " + name + "\n" + doc()?.documentElement?.outerHTML)
    await pause(10)
  }
}
const check = (name, ok) => {
  if (!ok) throw new Error("failed: " + name + "\n" + doc().documentElement.outerHTML)
  lines.push("ok " + name)
}
/** Loads a page. Later, sameDocument tells whether it was loaded again. */
const open = async (url) => {
  if (win().seen) {
    frame.src = "about:blank"
    await until("leave", () => win().location.href === "about:blank")
  }
  frame.src = url
  await until("open " + url, () => win().location.pathname === url && doc().readyState === "complete" && !win().seen)
  mark()
}
const mark = () => {
  win().seen = true
  win().addEventListener("error", (e) => errors.push(e.message))
  win().addEventListener("unhandledrejection", (e) => errors.push("rejection: " + (e.reason?.stack ?? e.reason)))
  const log = win().console.error
  win().console.error = (...args) => { errors.push(args.map((a) => a?.stack ?? String(a)).join(" ")); log(...args) }
}
const sameDocument = () => win().seen === true
/** Changes files of the app. Each edit is a name, old text, and new text. */
const edit = async (...edits) => {
  const res = await fetch("/@edit", { method: "POST", body: JSON.stringify(edits) })
  if (!res.ok) throw new Error(await res.text())
}
const run = async (test) => {
  try {
    await test()
    check("no errors: " + errors.join("\n"), errors.length === 0)
  } catch (e) {
    lines.push("FAIL " + (e.stack ?? e) + "\nerrors: " + errors.join("\n"))
  }
  fetch("/@report", { method: "POST", body: lines.join("\n") })
}
