import { follow, names, reload, swap } from "./client.js"

for (const name of names) {
	follow(name, { changed: (data) => (data?.sheets ? swap(data.sheets) : reload(name + " changed")) })
}
