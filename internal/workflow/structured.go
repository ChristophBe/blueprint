package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ChristophBe/dev-flow/internal/store"
)

// excerptLen caps the quoted part of a parse error.
const excerptLen = 80

// ParseStructured parses the output of a step as JSON. The whole output
// (trimmed, and without an optional Markdown code fence) must be one JSON
// value; otherwise the last JSON object or array embedded in the text is used,
// so an agent may add prose around its answer. Numbers are json.Number, so big
// integers keep their precision.
func ParseStructured(text string) (any, error) {
	t := strings.TrimSpace(text)
	if t == "" {
		return nil, errors.New("empty output")
	}
	t = stripFence(t)
	v, err := decodeAll(t)
	if err == nil {
		return v, nil
	}
	if v, ok := lastEmbedded(t); ok {
		return v, nil
	}
	return nil, fmt.Errorf("invalid JSON: %v (output: %q)", err, store.OneLine(text, excerptLen))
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

// lastEmbedded returns the last JSON object or array found in t.
func lastEmbedded(t string) (v any, ok bool) {
	for i := 0; i < len(t); {
		j := bytes.IndexAny([]byte(t[i:]), "{[")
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
