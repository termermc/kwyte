# vm

This is package `vm` of [Yaegi](https://github.com/traefik/yaegi) v2.0.2, without its tests. Its license is in `LICENSE`, and `LICENSE-Go` is for the parts that come from Go. The packages next to it (`gorelease`, `gosources`, `srchash`, `stdsrc`) are copies of Yaegi's internal packages. Its large tables of the standard library are not here, since the original module exports them.

Changes for Kwyte:

- `patch.go` replaces functions while a program runs.
- `load_host.go` loads a program that is partly compiled, and only prepares packages for running when something calls them.
- The edits in `kwyte.patch`, most of them with the comment `kwyte`.

`../../update.sh v2.x.y` replaces all of it with another version, applies the patch, and runs the tests. If the patch fails, nothing changes here. After an edit to one of Yaegi's own files, run `../../update.sh save`. The tests of package `interpret` and those of Kwy use it with apps.

Yaegi's own tests are not here. With these changes, 8 of them fail that pass without: `TestDefaultMaxStackDeep`, `TestFrameLocal`, `TestFrameLocalAllocs`, `TestFreeCellsNativeSize`, `TestMaxMemoryLocalCellPanic`, `TestMaxMemoryLocalCellRequests`, `TestMaxMemorySmallLocals` and `TestMaxStackExact`. The same ones fail in the original with `VM_OPT=-escape`, which turns off the optimization that `opts.go` turns off here.
