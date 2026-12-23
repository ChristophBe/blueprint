package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// ParseStructured parses the output of a step as JSON. Two behaviours, in
// this order; the first that applies wins:
//
//  1. Whole output: the trimmed output, without an optional Markdown code
//     fence (```json ... ```), is exactly one JSON value. A fence with prose
//     before or after it is not stripped, so such output falls through to 2.
//  2. Fenced block: the last Markdown code fence whose body is exactly one
//     JSON value (an array too) is used, so prose around a fenced answer is fine.
//  3. Embedded object: the last JSON object found in the text is used, so
//     an agent may add prose around its answer. When the text itself starts
//     with '{' or '[', an object that sits inside an unclosed bracket is
//     skipped, so output that is almost JSON (a missing closing brace) is an
//     error rather than having an inner object picked silently. In text that
//     starts with prose no such check is made, because stray quotes and braces
//     in prose would make it reject the real object. Unfenced embedded arrays
//     are never picked up, because brackets in log lines ("see [1]") would be
//     mistaken for data; such an array must be the whole output or fenced. The
//     search is bounded
//     (maxEmbeddedScan bytes of decoding work); objects beyond that are not
//     found.
//
// A top-level null is rejected: it would be indistinguishable from "no
// data". Numbers are json.Number, so big integers keep their precision.
//
// The error wraps the decoder's error and does not quote the output, which may
// hold secrets.
func ParseStructured(text string) (any, error) {
	t := strings.TrimSpace(text)
	if t == "" {
		return nil, errors.New("empty output: expected a JSON object, array or scalar value")
	}
	t = stripFence(t)
	v, err := decodeAll(t)
	if err == nil {
		if v == nil {
			return nil, errors.New("output is null, not a JSON object, array or scalar value")
		}
		return v, nil
	}
	if v, ok := lastFencedValue(t); ok {
		return v, nil
	}
	if v, ok := lastEmbeddedObject(t); ok {
		return v, nil
	}
	return nil, fmt.Errorf("invalid JSON: %w", err)
}

// fenceBlock matches a Markdown code fence anywhere in a text.
var fenceBlock = regexp.MustCompile("(?s)```[A-Za-z0-9_+.-]*\n(.*?)```")

// lastFencedValue returns the JSON value (object, array or scalar, not null)
// of the last code fence in t whose body is exactly one JSON value. It is how
// an array survives prose around it.
func lastFencedValue(t string) (any, bool) {
	ms := fenceBlock.FindAllStringSubmatch(t, -1)
	for i := len(ms) - 1; i >= 0; i-- {
		if v, err := decodeAll(strings.TrimSpace(ms[i][1])); err == nil && v != nil {
			return v, true
		}
	}
	return nil, false
}

// fenceTag matches the language tag line of a code fence.
var fenceTag = regexp.MustCompile(`^[A-Za-z0-9_+.-]*$`)

// stripFence removes a surrounding ```lang ... ``` fence. The first line of
// the body is dropped only when it is a bare language tag, so a one-line
// fence and a multi-line value starting on the fence line keep their content.
func stripFence(t string) string {
	if !strings.HasPrefix(t, "```") || !strings.HasSuffix(t, "```") || len(t) < 6 {
		return t
	}
	body := t[3 : len(t)-3]
	if i := strings.IndexByte(body, '\n'); i >= 0 && fenceTag.MatchString(strings.TrimSpace(body[:i])) {
		body = body[i+1:] // drop the language tag line
	}
	return strings.TrimSpace(body)
}

// decodeAll decodes t as exactly one JSON value.
func decodeAll(t string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(t))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after the JSON value")
	}
	return v, nil
}

// maxEmbeddedScan bounds the bytes lastEmbeddedObject feeds to decoders in
// total. Step output has no size cap, and an unclosed `{"a":{"a":...` would
// otherwise make every '{' scan to the end (quadratic).
const maxEmbeddedScan = 1 << 20

// lastEmbeddedObject returns the last JSON object found in t, within the
// maxEmbeddedScan budget.
func lastEmbeddedObject(t string) (v any, ok bool) {
	budget := maxEmbeddedScan
	var d depthScanner
	// Only text that starts like JSON is checked for unclosed nesting (almost
	// JSON must be an error, not an inner object). In prose, a stray quote or
	// brace ("error: unexpected {") must not hide the real object.
	guarded := t != "" && (t[0] == '{' || t[0] == '[')
	for i := 0; i < len(t) && budget > 0; {
		j := strings.IndexByte(t[i:], '{')
		if j < 0 {
			break
		}
		start := i + j
		if guarded && d.depthAt(t, start) > 0 {
			i = start + 1
			continue
		}
		chunk := t[start:]
		if len(chunk) > budget {
			chunk = chunk[:budget]
		}
		dec := json.NewDecoder(strings.NewReader(chunk))
		dec.UseNumber()
		var cur any
		if err := dec.Decode(&cur); err != nil {
			// a syntax error stops the decoder at its offset; anything else
			// (truncated input) may have read all of the chunk
			cost := len(chunk)
			var se *json.SyntaxError
			if errors.As(err, &se) && se.Offset > 0 && int(se.Offset) < cost {
				cost = int(se.Offset)
			}
			budget -= cost
			i = start + 1
			continue
		}
		n := int(dec.InputOffset())
		budget -= n
		v, ok = cur, true
		i = start + n
	}
	return v, ok
}

// depthScanner tracks the bracket depth of a text, ignoring brackets inside
// JSON strings, incrementally over a series of queries.
type depthScanner struct {
	pos, depth    int
	inStr, escape bool
}

// depthAt returns the depth at byte offset end; end must not decrease between
// calls.
func (d *depthScanner) depthAt(t string, end int) int {
	for ; d.pos < end; d.pos++ {
		c := t[d.pos]
		switch {
		case d.escape:
			d.escape = false
		case d.inStr:
			d.inStr = c != '"'
			d.escape = c == '\\'
		case c == '"':
			d.inStr = true
		case c == '{' || c == '[':
			d.depth++
		case (c == '}' || c == ']') && d.depth > 0:
			d.depth--
		}
	}
	return d.depth
}
