// Package transform applies configuration-driven normalization, Go naming,
// type overrides, and hierarchical service grouping to an ir.Spec.
package transform

import (
	"strings"
	"unicode"

	"github.com/oxidecomputer/oxide.go/internal/config"
)

// Namer converts OpenAPI identifiers into idiomatic Go exported and unexported names.
type Namer struct {
	initialisms map[string]string // lowercase -> canonical casing (e.g. "ipv4" -> "IPv4", "vpc" -> "VPC")
	renames     map[string]string // exact token/identifier overrides
}

// NewNamer builds a Namer from generator configuration.
func NewNamer(cfg *config.Config) *Namer {
	inits := make(map[string]string, len(cfg.Initialisms))
	for _, init := range cfg.Initialisms {
		inits[strings.ToLower(init)] = init
	}
	renames := make(map[string]string, len(cfg.Renames))
	for k, v := range cfg.Renames {
		renames[k] = v
	}
	return &Namer{
		initialisms: inits,
		renames:     renames,
	}
}

// genericTypeSuffixes are lowercase Rust/Schemars type suffixes concatenated directly
// onto generic schema names (e.g. "BinRangedouble", "Histogramuint64").
var genericTypeSuffixes = []string{
	"uint64", "uint32", "uint16", "uint8",
	"int64", "int32", "int16", "int8",
	"double", "float",
}

// Exported converts an arbitrary OpenAPI identifier (snake_case, kebab-case,
// camelCase, PascalCase) into an idiomatic exported Go identifier.
func (n *Namer) Exported(raw string) string {
	if raw == "" {
		return ""
	}
	if renamed, ok := n.renames[raw]; ok {
		return renamed
	}

	words := splitWords(raw)
	var b strings.Builder
	for _, w := range words {
		if renamed, ok := n.renames[w]; ok {
			b.WriteString(renamed)
			continue
		}
		lower := strings.ToLower(w)
		if canonical, ok := n.initialisms[lower]; ok {
			b.WriteString(canonical)
			continue
		}
		// Handle pluralized initialisms such as "vpcs" -> "VPCs", "ips" -> "IPs", "ids" -> "IDs".
		if strings.HasSuffix(lower, "s") && len(lower) > 2 {
			base := lower[:len(lower)-1]
			if canonical, ok := n.initialisms[base]; ok && !strings.HasSuffix(canonical, "s") {
				b.WriteString(canonical)
				b.WriteByte('s')
				continue
			}
		}
		b.WriteString(capitalizeFirst(lower))
	}
	out := b.String()
	if out == "" {
		return "X"
	}
	// Go identifiers cannot start with a digit.
	if unicode.IsDigit(rune(out[0])) {
		return "V" + out
	}
	return out
}

// Unexported converts an exported Go name into an unexported camelCase identifier
// suitable for sealed interfaces or private helpers (e.g. "IPRange" -> "ipRange").
func (n *Namer) Unexported(exported string) string {
	if exported == "" {
		return ""
	}
	runes := []rune(exported)
	i := 0
	for i < len(runes) && unicode.IsUpper(runes[i]) {
		i++
	}
	if i == 0 {
		return exported
	}
	if i == 1 || i == len(runes) {
		return strings.ToLower(string(runes[:i])) + string(runes[i:])
	}
	// Preserve the leading uppercase letter of the following word: "VPCSubnet" -> "vpcSubnet".
	return strings.ToLower(string(runes[:i-1])) + string(runes[i-1:])
}

// splitWords breaks snake_case, kebab-case, slash-separated, camelCase, and
// concatenated generic suffixes (like BinRangedouble) into word tokens.
func splitWords(s string) []string {
	// First split on any non-alphanumeric delimiter.
	var chunks []string
	var cur strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else if cur.Len() > 0 {
			chunks = append(chunks, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		chunks = append(chunks, cur.String())
	}

	var words []string
	for _, chunk := range chunks {
		// Split camelCase / PascalCase boundaries inside each chunk.
		sub := splitCamel(chunk)
		for _, part := range sub {
			words = append(words, splitGenericSuffix(part)...)
		}
	}
	return words
}

func splitCamel(s string) []string {
	runes := []rune(s)
	if len(runes) == 0 {
		return nil
	}
	var out []string
	start := 0
	for i := 1; i < len(runes); i++ {
		prev := runes[i-1]
		curr := runes[i]
		// Boundary: lowercase/digit followed by uppercase (e.g. "fooBar", "v4Net" -> keep "IPv4" together).
		if unicode.IsLower(prev) && unicode.IsUpper(curr) {
			out = append(out, string(runes[start:i]))
			start = i
			continue
		}
		// Boundary: acronym followed by capitalized word (e.g. "HTTPClient" -> "HTTP", "Client").
		if i+1 < len(runes) && unicode.IsUpper(prev) && unicode.IsUpper(curr) && unicode.IsLower(runes[i+1]) {
			// Keep "IPv4" / "IPv6" as a single token.
			if !(string(runes[start:i+1]) == "IP" && (runes[i+1] == 'v') && i+2 < len(runes) && (runes[i+2] == '4' || runes[i+2] == '6')) {
				out = append(out, string(runes[start:i]))
				start = i
			}
			continue
		}
		// Boundary: digit followed by uppercase (e.g. "IPv4Net" -> "IPv4", "Net").
		if unicode.IsDigit(prev) && unicode.IsUpper(curr) {
			out = append(out, string(runes[start:i]))
			start = i
			continue
		}
	}
	out = append(out, string(runes[start:]))
	return out
}

func splitGenericSuffix(part string) []string {
	lower := strings.ToLower(part)
	for _, suf := range genericTypeSuffixes {
		if len(lower) > len(suf) && strings.HasSuffix(lower, suf) {
			prefix := part[:len(part)-len(suf)]
			// Only split when the suffix wasn't already capitalized as its own word.
			if unicode.IsLower(rune(part[len(part)-len(suf)])) {
				return []string{prefix, suf}
			}
		}
	}
	return []string{part}
}

func capitalizeFirst(s string) string {
	if s == "" {
		return ""
	}
	runes := []rune(s)
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}
