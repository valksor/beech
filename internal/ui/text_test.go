package ui

import (
	"regexp"
	"testing"

	"github.com/dop251/goja"
)

// documentOfTheTest is as much of a document as the text helpers need.
const documentOfTheTest = `
function Node() {}
const element = (fields) => Object.assign(Object.create(Node.prototype), fields);
const document = {
  createElement: (tag) => element({
    tag, attributes: {}, children: [],
    setAttribute(name, value) { this.attributes[name] = value; },
    append(...more) { this.children.push(...more); },
  }),
  createTextNode: (text) => element({ text }),
};
`

// A text of a preview is a block of its own, and a long run of spaces in it cannot move text to a line of its own.
func TestATextOfAPreviewCannotPassForTwo(t *testing.T) {
	module := regexp.MustCompile(`(?m)^import [^;]*;$|^export `)
	vm := goja.New()
	if _, err := vm.RunString(documentOfTheTest + module.ReplaceAllString(pageFiles(t)["dom.js"], "")); err != nil {
		t.Fatal(err)
	}
	const blocks = "JSON.stringify(block(['one', '']).map((n) => " +
		"[n.tag, n.attributes.class, n.children.map((c) => c.text ?? c)]))"
	for _, c := range []struct{ call, want string }{
		{`safe('a' + ' '.repeat(600) + 'b')`, "a[600 spaces]b"},
		{`safe('a' + ' '.repeat(9) + 'b' + ' '.repeat(8) + 'c')`, "a[9 spaces]b        c"},
		{blocks, `[["span","text",["one"]],["span","text",[]]]`},
		// The full difference of the files stays as it is.
		{`asIs('+a' + ' '.repeat(20) + 'b').text`, "+a                    b\n"},
	} {
		got, err := vm.RunString(c.call)
		if err != nil || got.String() != c.want {
			t.Errorf("%s: %v %v, and not %q", c.call, err, got, c.want)
		}
	}
}
