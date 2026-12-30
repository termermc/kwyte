// Applies changes to the code of a page, for start.js or what replaces it.
import { follow, reload } from "../@kwyte/client.js"
import { update } from "./@hot/client.js"

let following

/**
 * Follows the code of an app, which is what start got. updated({ latest, stale }) runs after
 * functions were replaced. Without it, the page loads again.
 */
export const followCode = (app, updated) => {
  if (following !== undefined && following !== app.version) return reload("two programs have different versions")
  following = app.version
  follow(app.environment, {
    state: app.version + "." + app.version,
    changed: (data) =>
      updated && app.version
        ? update(data.update, new URL(app.base, location.href).href, { updated, reload: (reasons) => reload(...reasons) })
        : reload("the program changed"),
  })
}
