package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ParseStructured parses the output of a step as JSON. The whole output
// (trimmed, and without an optional Markdown code fence) must be one JSON
// value. Failing that, the last JSON object embedded in the text is used, so
// an agent may add prose around its answer. Embedded arrays are not picked up,
// because brackets in log lines or footnotes ("see [1]") would be mistaken for
// data; an array must be the whole output. A top-level null is rejected: it
// would be indistinguishable from "no data". Numbers are json.Number, so big
// integers keep their precision.
//
// The error wraps the decoder's error and does not quote the output, which may
// hold secrets.
func ParseStructured(text string) (any, error) {
	t := strings.TrimSpace(text)
	if t == "" {
		return nil, errors.New("empty output")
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

// stripFence removes a surrounding ```lang ... ``` fence.
func stripFence(t string) string {
	if !strings.HasPrefix(t, "```") || !strings.HasSuffix(t, "```") || len(t) < 6 {
		return t
	}
	body := t[3 : len(t)-3]
	if i := strings.IndexByte(body, '\n'); i >= 0 {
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

// lastEmbeddedObject returns the last JSON object found in t.
func lastEmbeddedObject(t string) (v any, ok bool) {
	for i := 0; i < len(t); {
		j := strings.IndexByte(t[i:], '{')
		if j < 0 {
			break
		}
		start := i + j
		dec := json.NewDecoder(strings.NewReader(t[start:]))
		dec.UseNumber()
		var cur any
		if err := dec.Decode(&cur); err != nil {
			i = start + 1
			continue
		}
		v, ok = cur, true
		i = start + int(dec.InputOffset())
	}
	return v, ok
}
