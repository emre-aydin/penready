package markup

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func check(t *testing.T, src string) []string {
	t.Helper()
	root, err := html.Parse(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	return Check([]byte(src), root)
}

func TestValid(t *testing.T) {
	for _, src := range []string{
		"", "text", "<p>one<p>two", "<p>a<div>b</div><p>c", "<ul><li>a<li>b<ul><li>c</ul></ul>",
		"<ul><li><p>a<li><p>b</ul>", "<dl><dt>a<dd>b<dt>c<dd><p>d</dl>",
		"<table><tr><td>a<td><p>b<tr><th>c</table>",
		"<table><thead><tr><th>a<tbody><tr><td><table><tr><td>x</table><tfoot><tr><td>b</table>",
		"<select><option>a<option selected>b</select>", "<select><optgroup label=x><option>a<optgroup label=y><option>b</select>",
		"<!DOCTYPE html><html lang=en><head><title>a < b</title><style>p > b {}</style></head><body><p>x</p></body></html>\n",
		"<!DOCTYPE html><title>x</title><p>y", "<head><title>x</title><body>y", "x</body></html>",
		"a<br>b<br/>c<img src=x><input name=a><hr>", "<textarea>\n<b></textarea>", "a <!-- <p> --> b", "<p>x<table><tr><td>y</table></p>",
		"R&D 1 < 2 &amp; <b>x</b>y<i>z</i>", "<pre>\nx</pre>", "<a href=x><div>y</div></a>", "<label>a <input name=b> c</label>",
		`<p title="a b=b a=c" class='x="1"' id = z hidden>x`, `<input name=a value=a/b required>`, "<P>x</P><DIV Class=a></DIV>", "<form><fieldset><legend>x</legend><p>y</fieldset></form>",
	} {
		if p := check(t, src); len(p) > 0 {
			t.Errorf("%q: %v", src, p)
		}
	}
}

func TestInvalid(t *testing.T) {
	for src, want := range map[string]string{
		"<b>x":                                  "line 1: <b> is not closed",
		"<p>\n<b>x</p>":                         "line 2: <b> is not closed before </p>",
		"<b><i>x</b></i>":                       "<i> is not closed before </b>",
		"<div>\n\n</span></div>":                "line 3: </span> has no matching start tag",
		"<p><div>x</div></p>":                   "</p> has no matching",
		"<div/>x":                               "<div/> does not close",
		"x<!-- y":                               "comment is not closed",
		"x<?php ?>":                             "not valid HTML",
		"x<p class":                             "not finished",
		"<p id=a id=b>x":                        `attribute "id" more than once`,
		"<table><div>x</div><tr><td>y</table>":  "content that is not in a table cell",
		"<table>x<tr><td>y</table>":             "content that is not in a table cell",
		"<p><span><div>x</div></span>":          "<div> is not allowed inside <span>",
		"<b><p>x</b>":                           "not allowed inside",
		"<a href=x>x<a href=y>y</a></a>":        "<a> is not allowed inside <a>",
		"<form><form></form></form>":            "<form> is not allowed inside <form>",
		"<textarea>x":                           "<textarea> is not closed",
		"<!DOCTYPE html><p><table></table></p>": "</p> has no matching",
		"<tr><td>x</td></tr>":                   "not allowed here",
	} {
		if p := check(t, src); !strings.Contains(strings.Join(p, "\n"), want) {
			t.Errorf("%q: got %v, want %q", src, p, want)
		}
	}
}
