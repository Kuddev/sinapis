package markdown

// SourceRange names the original UTF-8 bytes of a displayed inline span.
// Delimiters and link destinations lie between these ranges, never inside them.
type SourceRange struct{ Start, End int }

// Inline parses a single line with the same grammar as Document, retaining the
// exact source range of every displayed span. Storage is reused on Parse.
// It is intended for editors: source[range.Start:range.End] == span.Text.
type Inline struct {
	parser Document
	ranges []SourceRange
}

func (in *Inline) Parse(source string) {
	in.parser.spans = in.parser.spans[:0]
	in.ranges = in.ranges[:0]
	in.parser.positions = &in.ranges
	in.parser.inline(source, 0, "", 0)
}

func (in *Inline) Spans() []Span         { return in.parser.spans }
func (in *Inline) Ranges() []SourceRange { return in.ranges }

func (d *Document) appendInline(span Span, start int) {
	d.spans = append(d.spans, span)
	if d.positions != nil {
		*d.positions = append(*d.positions, SourceRange{start, start + len(span.Text)})
	}
}
