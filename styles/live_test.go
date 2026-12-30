package styles

import (
	"strings"
	"testing"

	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/css"
)

func TestLiveStyles(t *testing.T) {
	const start = "package a\n\nimport \"pkg.termer.net/kwyte/css\"\n\nvar sheet = css.New(\"s\")\nvar a = sheet.Class(\"a\", \"x: 1\")\nvar _ = css.Raw(`b { x: 1 }`)\nvar _ = css.Raw(`c { x: 1 }`)\nvar d = css.Class(\"d\", \"x: \" + one)\nconst one = \"1\"\n"
	rules := []css.Rule{
		{Sheet: "s", Kind: css.KindSheet, Name: "s"}, {Sheet: "s", Kind: css.KindClass, Name: "a", Body: "x: 1"},
		{Sheet: css.GlobalName, Kind: css.KindRaw, Body: "b { x: 1 }"}, {Sheet: css.GlobalName, Kind: css.KindRaw, Body: "c { x: 1 }"},
		{Sheet: css.GlobalName, Kind: css.KindClass, Name: "d", Body: "x: 1"},
	}
	for _, test := range []struct {
		name   string
		edits  []string // old and new text
		code   bool     // whether the last one changes more than CSS
		styles string   // of s and styles
		err    string
	}{
		{"nothing", nil, false, ".a { x: 1 }\n|b { x: 1 }\nc { x: 1 }\n.d { x: 1 }\n", ""},
		{"class", []string{"x: 1", "x: 2"}, false, ".a { x: 2 }\n|b { x: 1 }\nc { x: 1 }\n.d { x: 1 }\n", ""},
		{"rules without a name", []string{"b { x: 1", "b { x: 2", "c { x: 1", "e { x: 3", "b { x: 2", "b { x: 4"}, false, ".a { x: 1 }\n|b { x: 4 }\ne { x: 3 }\n.d { x: 1 }\n", ""},
		{"constant", []string{"one = \"1\"", "one = \"2\""}, true, ".a { x: 1 }\n|b { x: 1 }\nc { x: 1 }\n.d { x: 1 }\n", ""},
		{"code", []string{"const one", "func f() {}\nconst one"}, true, ".a { x: 1 }\n|b { x: 1 }\nc { x: 1 }\n.d { x: 1 }\n", ""},
		{"new class", []string{"const one", "var e = sheet.Class(\"e\", \"x: 5\")\nconst one"}, true, ".a { x: 1 }\n.e { x: 5 }\n|b { x: 1 }\nc { x: 1 }\n.d { x: 1 }\n", ""},
		{"mistake", []string{"x: 1\"", "x: 2\"", "x: 2\"", "x: 3 }\""}, false, ".a { x: 2 }\n|b { x: 1 }\nc { x: 1 }\n.d { x: 1 }\n", "a.go:6: css: a: there is a } without a {"},
		{"syntax error", []string{"x: 1\"", "x: 2"}, true, ".a { x: 1 }\n|b { x: 1 }\nc { x: 1 }\n.d { x: 1 }\n", ""},
		{"other method", []string{"const one", "var e = other.Class(\"e\", \"1\")\nconst one", "\"1\")", "\"2\")"}, true, ".a { x: 1 }\n|b { x: 1 }\nc { x: 1 }\n.d { x: 1 }\n", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			file := func(text string) []kwyte.File { return []kwyte.File{{Path: "a.go", Text: []byte(text)}} }
			text := start
			var l liveStyles
			l.see(file(text))
			l.follow(rules, l.source())
			var others []kwyte.File
			for i := 0; i < len(test.edits); i += 2 {
				if !strings.Contains(text, test.edits[i]) {
					t.Fatalf("no %s", test.edits[i])
				}
				text = strings.Replace(text, test.edits[i], test.edits[i+1], 1)
				others = l.see(file(text))
			}
			if (len(others) > 0) != test.code {
				t.Errorf("files with other changes: %v", others)
			}
			s, _ := l.text("s")
			global, _ := l.text(css.GlobalName)
			if got := s + "|" + global; got != test.styles {
				t.Errorf("got\n%s\nwant\n%s", got, test.styles)
			}
			if _, errs := l.status(); strings.Join(errs, "\n") != test.err {
				t.Errorf("got errors %q", errs)
			}
		})
	}
}
