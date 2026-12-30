// Starts an entry during development, unless Config.Start replaces this.
import { followCode } from "./browser.js"

/**
 * app has these fields:
 *
 * - environment: the name of the environment
 * - entry: the name of the entry
 * - version: of all modules, or empty if the program never compiled. Then there is nothing
 *   to load, but followCode must still be called, so that the page loads again later.
 * - base: what the URLs of all modules start with
 * - entries: the URLs of the modules of all entries, by name
 * - modules: the URLs of the modules in Config.Modules, by package
 * - refresh: the URL and the name of Config.Refresh
 * - states: of all environments, for a page whose HTML is not from the development server
 */
export const start = async (app) => {
  let refresh
  followCode(app, app.refresh && (({ latest, stale }) => refresh?.(latest, stale)))
  if (!app.version) return
  if (app.refresh) {
    refresh = (await import(app.refresh.url))[app.refresh.name]
    if (!refresh) throw new Error("the package of Config.Refresh does not export " + app.refresh.name)
  }
  await import(app.entries[app.entry])
}
