package layout

import (
	"strings"

	"golang.org/x/net/html"
)

// Attributes that are used, or that make no difference in a PDF.
var (
	globalAttrs = words(`id class style title lang role hidden tabindex translate spellcheck autocomplete autofocus
		autocapitalize inputmode enterkeyhint accesskey`)
	tagAttrs = map[string]map[string]bool{
		"html": words("xmlns"), "meta": words("charset name content http-equiv property"),
		"link": words("rel href type sizes"), "style": words("type"),
		"a": words("href target rel type hreflang"), "img": words("src alt width height loading decoding"),
		"form":     words("action method enctype name target novalidate accept-charset"),
		"input":    words("type name value checked required readonly disabled maxlength size placeholder"),
		"textarea": words("name rows cols required readonly disabled maxlength placeholder"),
		"select":   words("name required disabled multiple"), "option": words("value selected"), "optgroup": words("label"),
		"label": words("for"), "fieldset": words("name"), "ol": words("start"), "time": words("datetime"),
		"td": words("colspan rowspan headers"), "th": words("colspan rowspan headers scope abbr"),
		"blockquote": words("cite"), "ins": words("cite datetime"), "del": words("cite datetime"),
	}
	dataAttrs = []string{"data-signature", "data-anchor", "data-page-header", "data-page-footer", "data-page-number",
		"data-page-count"}
	oldAttrs = words("align valign bgcolor border cellpadding cellspacing width height color face nowrap")
)

func words(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

func (b *builder) checkAttrs(n *html.Node) {
	if !allowedTags[n.Data] && n.Data != "option" && n.Data != "optgroup" {
		return // the element itself is reported
	}
	for _, a := range n.Attr {
		switch {
		case globalAttrs[a.Key] || tagAttrs[n.Data][a.Key] || strings.HasPrefix(a.Key, "aria-"):
		case a.Key == "dir" && strings.EqualFold(a.Val, "ltr"):
		case a.Key == "media" && (n.Data == "style" || n.Data == "link"):
			if m := strings.ToLower(strings.TrimSpace(a.Val)); m != "" && m != "all" && m != "print" {
				b.problems.add("media=%q on <%s> is not supported, only print and all", a.Val, n.Data)
			}
		case strings.HasPrefix(a.Key, "data-"):
			b.checkDataAttr(n, a.Key)
		case oldAttrs[a.Key]:
			b.problems.add("attribute %q on %s is not supported, use CSS", a.Key, describe(n))
		default:
			b.problems.add("attribute %q on %s is not supported", a.Key, describe(n))
		}
	}
}

// checkDataAttr allows data attributes of others, but not those that look
// like a misspelled one of penready.
func (b *builder) checkDataAttr(n *html.Node, key string) {
	for _, known := range dataAttrs {
		if key == known {
			if key == "data-anchor" && !has(n, "data-signature") &&
				n.Data != "input" && n.Data != "select" && n.Data != "textarea" {
				b.problems.add("data-anchor on %s has no effect, it needs a form field or data-signature", describe(n))
			}
			return
		}
	}
	for _, known := range dataAttrs {
		limit := 2
		if known == "data-anchor" {
			limit = 1 // data-author is something else
		}
		if distance(key, known) <= limit {
			b.problems.add("unknown attribute %q on %s, did you mean %q?", key, describe(n), known)
			return
		}
	}
	if strings.HasPrefix(key, "data-page-") || strings.HasPrefix(key, "data-sign") {
		b.problems.add("unknown attribute %q on %s (penready has %s)", key, describe(n), strings.Join(dataAttrs, ", "))
	}
}

// distance is the number of inserted, removed, changed or swapped characters
// between a and b.
func distance(a, b string) int {
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			change := d[i-1][j-1]
			if a[i-1] != b[j-1] {
				change++
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, change)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}
