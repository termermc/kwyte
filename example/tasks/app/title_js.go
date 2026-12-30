package app

import "syscall/js"

func setTitle(s string) { js.Global().Get("document").Set("title", s) }
