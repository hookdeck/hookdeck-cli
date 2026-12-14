package main

import (
	"os"
	"strings"
	"testing"
)

func TestHandWrittenSectionsSkipsGeneratedBlocksAndFences(t *testing.T) {
	doc := "## Table of Contents\n\n<!-- GENERATE_TOC:START -->\n- [x](#x)\n<!-- GENERATE_END -->\n" +
		"## Alpha\n\n<!-- GENERATE:login:START -->\n## Login\n<!-- GENERATE_END -->\n" +
		"## Beta\n\n```\n## not a heading\n```\n\n<!-- GENERATE:gateway:START -->\n## Alpha\n<!-- GENERATE:gateway:END -->\n" +
		"## Gamma\n### Sub\n"
	got := strings.Join(handWrittenSections(doc), "|")
	if got != "Alpha|Beta|Gamma" {
		t.Fatalf("got %q", got)
	}
}

// Every section of the committed REFERENCE.md has a table-of-contents entry and
// every entry has a section.
func TestReferenceTOCMatchesSections(t *testing.T) {
	raw, err := os.ReadFile("../../REFERENCE.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	want := generateTOC(nil, handWrittenSections(doc))
	start := strings.Index(doc, "<!-- GENERATE_TOC:START -->\n") + len("<!-- GENERATE_TOC:START -->\n")
	end := strings.Index(doc[start:], "\n<!-- GENERATE_END -->")
	if got := doc[start : start+end]; got != want {
		t.Fatalf("REFERENCE.md table of contents is out of date; run go run ./tools/generate-reference\ngot:\n%s\nwant:\n%s", got, want)
	}
}
