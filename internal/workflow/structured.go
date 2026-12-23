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
//  2. Embedded object: the last JSON object found in the text is used, so
//     an agent may add prose around its answer. An object that sits inside
//     an unclosed '{' or '[' is skipped, so output that is almost JSON (a
//     missing closing brace) is an error rather than having an inner object
//     picked silently. Embedded arrays are never
//     picked up, because brackets in log lines ("see [1]") would be mistaken
//     for data; an array must be the whole output. The search is bounded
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
	if v, ok := lastEmbeddedObject(t); ok {
		return v, nil
	}
	return nil, fmt.Errorf("invalid JSON: %w", err)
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
	for i := 0; i < len(t) && budget > 0; {
		j := strings.IndexByte(t[i:], '{')
		if j < 0 {
			break
		}
		start := i + j
		if d.depthAt(t, start) > 0 {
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
