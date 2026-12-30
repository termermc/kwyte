//go:build !js

package css

import (
	"strings"
	"testing"
)

var (
	page   = New("page")
	card   = Class("card", "\n\tcolor: red;\n\t&:hover { color: blue }\n")
	title  = page.Class("title", " margin: 0 ")
	_      = Raw(":root { --x: 1px }")
	spin   = Keyframes("spin", "to { rotate: 1turn }")
	_      = page.FontFace("font-family: x; src: url(//a.test/x{.woff2)")
	mirror = Vendor("mirror", ".cm { color: red }\n")
	empty  = New("empty")
	helped = helper("helped")
)

func helper(name string) string { return empty.Class(name, "") }

func TestFiles(t *testing.T) {
	want := map[string]string{
		"style":  ".card {\n\tcolor: red;\n\t&:hover { color: blue }\n}\n:root { --x: 1px }\n@keyframes spin { to { rotate: 1turn } }\n",
		"page":   ".title { margin: 0 }\n@font-face { font-family: x; src: url(//a.test/x{.woff2) }\n",
		"mirror": ".cm { color: red }\n",
		"empty":  ".helped {}\n",
	}
	list := Files()
	if len(list) != len(want) || list[0].Sheet != GlobalName {
		t.Errorf("got %v", list)
	}
	for _, f := range list {
		if f.Text != want[f.Sheet] {
			t.Errorf("%s: got\n%s", f.Sheet, f.Text)
		}
		if len(f.Name()) != len(f.Sheet)+len("-12345678.css") {
			t.Errorf("the name of %s is %s", f.Sheet, f.Name())
		}
	}
	if SheetOf(title) != "page" || SheetOf(card) != GlobalName || SheetOf("x") != "" {
		t.Error("wrong sheets of classes")
	}
	for _, r := range Rules() {
		if r.Package != "pkg.termer.net/kwyte/css" || r.Kind != KindSheet && !strings.Contains(r.Pos, ".go:") {
			t.Errorf("%s %s is in package %q at %q", r.Kind, r.Name, r.Package, r.Pos)
		}
	}
}

func TestLate(t *testing.T) {
	defer func() {
		if s, _ := recover().(string); !strings.Contains(s, "must be variables of a package") {
			t.Errorf("got %q", s)
		}
	}()
	Class("late", "")
}

func TestCheck(t *testing.T) {
	for _, test := range []struct {
		r    Rule
		want string
	}{
		{Rule{Kind: KindClass, Name: "a", Body: `content: "}"; /* } */ &::before { content: '\'{' }`}, ""},
		{Rule{Kind: KindClass, Name: "a:hover"}, "states such as :hover"},
		{Rule{Kind: KindClass, Name: "a b"}, "cannot be a name"},
		{Rule{Kind: KindClass, Name: ""}, "cannot be a name"},
		{Rule{Kind: KindClass, Name: "a", Body: "} body { color: red"}, "there is a } without a {"},
		{Rule{Kind: KindClass, Name: "a", Body: "&:hover { color: red"}, "a: a { is not closed"},
		{Rule{Kind: KindClass, Name: "a", Body: "width: calc(1px }"}, "there is a } without a {"},
		{Rule{Kind: KindClass, Name: "a", Body: "content: \"x"}, "a string has no end"},
		{Rule{Kind: KindRaw, Body: "/* x"}, "a comment has no end"},
		{Rule{Kind: KindRaw, Body: "a { b: url(x"}, "a ( is not closed"},
		{Rule{Kind: KindSheet, Name: "../x"}, "cannot be the name of a sheet"},
	} {
		err := test.r.Check()
		if test.want == "" && err != nil || test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
			t.Errorf("%v: got %v", test.r, err)
		}
	}
}
