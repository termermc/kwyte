// Stands for a bundler.
const fs = require("node:fs")
const [out, mode] = process.argv.slice(2)
const text = fs.readFileSync("text.txt", "utf8").trim()
if (text === "") throw new Error("no text")
fs.mkdirSync(out + "/parts")
fs.writeFileSync(out + "/main.js", `import { text } from "./parts/text.js"\ndocument.getElementById("node").textContent = text\n`)
fs.writeFileSync(out + "/parts/text.js", `export const text = ${JSON.stringify(text + " " + mode)}\n`)
fs.writeFileSync(out + "/data.txt", text)
