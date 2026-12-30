// Command frame is a second program, which knows nothing about the other.
package main

import "syscall/js"

func main() {
	js.Global().Get("document").Call("getElementById", "frame").Set("textContent", "frame one")
}
