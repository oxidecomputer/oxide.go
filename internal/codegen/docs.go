package codegen

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

// writeOpDoc writes an operation's doc comment. The first sentence starts with
// the method name and turns the imperative OpenAPI summary ("Create instance")
// into a description ("Create creates instance."), as Go doc comments expect.
// The OpenAPI description, extra notes, and any deprecation notice follow as
// separate paragraphs.
func (g *generator) writeOpDoc(buf *bytes.Buffer, op *ir.Operation, extra ...string) {
	paragraphs := []string{opDocSentence(op)}
	if op.Description != "" && op.Description != op.Summary {
		paragraphs = append(paragraphs, op.Description)
	}
	paragraphs = append(paragraphs, extra...)
	if op.Deprecated {
		paragraphs = append(paragraphs, "Deprecated: this endpoint is marked deprecated in the OpenAPI specification.")
	}
	writeDoc(buf, "", strings.Join(paragraphs, "\n\n"))
}

func opDocSentence(op *ir.Operation) string {
	summary := strings.TrimSpace(op.Summary)
	verb, rest, _ := strings.Cut(summary, " ")
	if verb == "" {
		return fmt.Sprintf("%s calls %s %s.", op.GoMethodName, op.Method, op.Path)
	}
	sentence := op.GoMethodName + " " + thirdPerson(strings.ToLower(verb))
	if rest != "" {
		sentence += " " + rest
	}
	if !strings.HasSuffix(sentence, ".") {
		sentence += "."
	}
	return sentence
}

// thirdPerson conjugates an imperative English verb ("fetch") into its
// third-person singular form ("fetches").
func thirdPerson(verb string) string {
	switch {
	case strings.HasSuffix(verb, "s"), strings.HasSuffix(verb, "sh"), strings.HasSuffix(verb, "ch"),
		strings.HasSuffix(verb, "x"), strings.HasSuffix(verb, "z"):
		return verb + "es"
	case len(verb) > 1 && strings.HasSuffix(verb, "y") && !strings.ContainsRune("aeiou", rune(verb[len(verb)-2])):
		return verb[:len(verb)-1] + "ies"
	default:
		return verb + "s"
	}
}

// writeDoc writes a Go doc comment block with proper // prefixes.
func writeDoc(buf *bytes.Buffer, indent, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	prefix := indent + "// "
	width := docWidth - utf8.RuneCountInString(prefix)
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if line == "" {
			buf.WriteString(indent + "//\n")
			continue
		}
		for _, wrapped := range wrapLine(line, width) {
			buf.WriteString(prefix + wrapped + "\n")
		}
	}
}

// docWidth is the maximum width of a generated doc comment line, counting
// indentation tabs as one character. Words longer than the width, such as
// URLs, stay on one line.
const docWidth = 80

// wrapLine splits line into lines of at most width characters at spaces.
// Indented lines are code blocks in Go doc comments, so they stay as is.
func wrapLine(line string, width int) []string {
	if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
		return []string{line}
	}
	var lines []string
	var cur string
	for _, word := range strings.Fields(line) {
		if cur != "" && utf8.RuneCountInString(cur)+1+utf8.RuneCountInString(word) > width {
			lines = append(lines, cur)
			cur = ""
		}
		if cur != "" {
			cur += " "
		}
		cur += word
	}
	return append(lines, cur)
}
