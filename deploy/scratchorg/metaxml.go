package scratchorg

import (
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

// Metadata files are changed as text, at positions found by parsing them:
// writing XML back from a parsed tree would reformat the whole file, and
// what a rule doesn't touch has to stay as it was, byte for byte.

// element is an XML element and its place in the text it was parsed from.
type element struct {
	tag        string
	start, end int // the element, from its "<" to after its last ">"
	open       int // where its content starts
	text       string
	children   []*element
}

func parseXML(text string) (*element, error) {
	d := xml.NewDecoder(strings.NewReader(text))
	var root *element
	var stack []*element
	for {
		start := int(d.InputOffset())
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			e := &element{tag: t.Name.Local, start: start, open: int(d.InputOffset())}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.children = append(p.children, e)
			} else {
				root = e
			}
			stack = append(stack, e)
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text += string(t)
			}
		case xml.EndElement:
			e := stack[len(stack)-1]
			e.end = int(d.InputOffset())
			stack = stack[:len(stack)-1]
		}
	}
	if root == nil {
		return nil, errors.New("no XML element")
	}
	return root, nil
}

// child returns the text of the first child with tag, "" if there is none.
func (e *element) child(tag string) string {
	for _, c := range e.children {
		if c.tag == tag {
			return strings.TrimSpace(c.text)
		}
	}
	return ""
}

// canonical is the element without formatting, to compare elements that may
// be indented differently.
func (e *element) canonical() string {
	var b strings.Builder
	e.writeCanonical(&b)
	return b.String()
}

func (e *element) writeCanonical(b *strings.Builder) {
	b.WriteString("<" + e.tag + ">")
	if len(e.children) == 0 {
		xml.EscapeText(b, []byte(strings.TrimSpace(e.text)))
	}
	for _, c := range e.children {
		c.writeCanonical(b)
	}
	b.WriteString("</>")
}

// edit replaces text[start:end].
type edit struct {
	start, end int
	text       string
}

// remove takes an element out of text, with the whitespace before it.
func remove(text string, e *element) edit {
	start := e.start
	for start > 0 && strings.ContainsRune(" \t\r\n", rune(text[start-1])) {
		start--
	}
	return edit{start: start, end: e.end}
}

// document is a metadata file cut into the elements directly below its
// root. It keeps what each was, so that a change can be undone in a later
// version of the file.
type document struct {
	head, tail string
	parts      []part
}

// part is one element below the root, with what precedes it.
type part struct {
	was, now string   // now is "" once the part is removed
	element  *element // of was; its positions are the file's
}

func parseDocument(text string) (*document, error) {
	root, err := parseXML(text)
	if err != nil {
		return nil, err
	}
	d := &document{head: text[:root.open]}
	pos := root.open
	for _, c := range root.children {
		s := text[pos:c.end]
		d.parts = append(d.parts, part{was: s, now: s, element: c})
		pos = c.end
	}
	d.tail = text[pos:]
	return d, nil
}

func (d *document) text() string {
	var b strings.Builder
	b.WriteString(d.head)
	for _, p := range d.parts {
		b.WriteString(p.now)
	}
	b.WriteString(d.tail)
	return b.String()
}

// change applies a rule to the document as it is now. The rule returns its
// edits in order, not overlapping, each inside one element below the root.
func (d *document) change(rule func(text string, root *element) []edit) (bool, error) {
	text := d.text()
	root, err := parseXML(text)
	if err != nil {
		return false, err
	}
	edits := rule(text, root)
	if len(edits) == 0 {
		return false, nil
	}
	start := len(d.head)
	for i := range d.parts {
		p := &d.parts[i]
		end := start + len(p.now)
		var b strings.Builder
		pos := start
		for len(edits) > 0 && edits[0].end <= end {
			b.WriteString(text[pos:edits[0].start] + edits[0].text)
			pos = edits[0].end
			edits = edits[1:]
		}
		b.WriteString(text[pos:end])
		p.now = b.String()
		start = end
	}
	return true, nil
}
