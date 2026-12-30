// Tells a page during development about changes. See DESIGN.md for the protocol.

/** What the page's HTML was made with: the states of the environments by name. */
const initial = new URLSearchParams(
  performance.getEntriesByType("navigation")[0]?.serverTiming?.find((t) => t.name === "kwyte")?.description ?? "",
)

/** Whether the page is the response to a form, which cannot be loaded again. */
export const sent = initial.has("@sent")

/** The names of the environments that this page can follow without a script of their own. */
export const names = [...initial.keys()].filter((name) => !name.startsWith("@"))

const followed = new Map()
let source
let last = Promise.resolve()
let leaving = false

/**
 * Follows an environment. changed(data, { from, to }) runs when its state is not the
 * page's anymore, with what the environment says about that. It can return a promise, and
 * nothing else changes before that is done. If it fails, the page loads again.
 *
 * state is what the page has. The default is that of its HTML. If that is not known
 * either, the page has whatever is current.
 */
export const follow = (name, { state = initial.get(name) ?? "?", changed }) => {
  followed.set(name, { state, changed })
  connect()
  return () => followed.delete(name) && connect()
}

/** Loads the page again, unless it is the response to a form. */
export const reload = (...reasons) => {
  if (leaving) return
  if (sent) {
    console.info("[kwyte] this page is the response to a form, so it still shows what the server sent before: " + reasons.join(", "))
    return
  }
  leaving = true
  source?.close()
  console.info("[kwyte] loading the page again: " + reasons.join(", "))
  location.reload()
}

let show

/** Sets what shows errors. It gets a list, which is empty once they are fixed. */
export const onErrors = (f) => {
  show = f
}

/** Shows errors on top of the page, or removes them if there are none. */
export const showErrors = (errors) => {
  document.getElementById("kwyte-errors")?.remove()
  if (errors.length === 0) return
  const el = document.createElement("pre")
  el.id = "kwyte-errors"
  el.style = "position:fixed;inset:auto 0 0 0;margin:0;padding:1rem;max-height:50vh;overflow:auto;z-index:2147483647;background:#2b0b0b;color:#ffd7d7;font:14px/1.5 monospace;white-space:pre-wrap"
  el.textContent = errors.join("\n")
  document.body.append(el)
}
show = showErrors

/**
 * Shows new versions of style sheets, given the paths of their URLs and what identifies
 * each version. The old ones stay until the new ones are there. If no element has one of
 * them, another sheet may import it, so all are loaded again.
 */
export const swap = (sheets) => {
  const links = [...document.querySelectorAll("link[rel=stylesheet]")].filter((l) => new URL(l.href).origin === location.origin)
  const paths = new Set(links.map((l) => new URL(l.href).pathname))
  for (const [path, version] of Object.entries(sheets)) {
    const found = paths.has(path) || path.includes("/@")
    for (const link of links) if (!found || new URL(link.href).pathname === path) swapLink(link, version)
  }
}

const swapLink = (old, version) => {
  // An element can still wait for its replacement.
  while (old.nextSibling?.kwyteReplaces === old) old = old.nextSibling
  const el = old.cloneNode()
  el.kwyteReplaces = old
  const url = new URL(old.href)
  url.searchParams.set("@v", version)
  el.setAttribute("href", url.pathname + url.search)
  const done = () => {
    for (let e = old; e; ) {
      const before = e.kwyteReplaces
      e.remove()
      e = before
    }
    delete el.kwyteReplaces
  }
  el.addEventListener("load", done)
  el.addEventListener("error", done)
  old.after(el)
}

const receive = async (own, { errors, states = {}, data = {}, order = [] }) => {
  if (errors) show(errors)
  for (const name of order) {
    const f = followed.get(name)
    if (own !== source) return // the next connection starts from the same states
    if (!f || leaving) continue
    const from = f.state
    f.state = states[name]
    if (from !== "?") await f.changed?.(data[name], { from, to: f.state })
  }
}

let waiting = false

/** Connects again with the current states, once the current script is done. */
const connect = () => {
  if (waiting) return
  waiting = true
  queueMicrotask(() => {
    waiting = false
    source?.close()
    source = undefined
    // Pages in the background wait, since browsers only allow six connections to a server.
    if (leaving || document.visibilityState === "hidden") return
    const states = new URLSearchParams([...followed].map(([name, f]) => [name, f.state]))
    const own = (source = new EventSource(new URL("events?states=" + encodeURIComponent(states), import.meta.url)))
    own.onmessage = ({ data }) => {
      last = last.then(() => own === source && receive(own, JSON.parse(data))).catch((e) => {
        console.error("[kwyte] an update failed", e)
        reload("an update failed")
      })
    }
  })
}

document.addEventListener("visibilitychange", connect)
addEventListener("pagehide", () => source?.close())
addEventListener("pageshow", (e) => e.persisted && connect())
connect()
