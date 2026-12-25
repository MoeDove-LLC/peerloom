package ixf

import (
	"bytes"
	"encoding/json"
	"slices"
)

// object is a JSON object that keeps its keys in order. Consumers of the
// export compare documents as text, and optional keys must be absent rather
// than null, which structs express poorly.
type object []pair

type pair struct {
	key   string
	value any
}

func (o *object) put(key string, value any) { *o = append(*o, pair{key, value}) }

// text adds a key only when there is something to say.
func (o *object) text(key, value string) {
	if value != "" {
		o.put(key, value)
	}
}

func (o object) without(keys []string) object {
	return slices.DeleteFunc(o, func(p pair) bool { return slices.Contains(keys, p.key) })
}

func (o object) MarshalJSON() ([]byte, error) {
	b := &bytes.Buffer{}
	e := json.NewEncoder(b)
	e.SetEscapeHTML(false)
	b.WriteByte('{')
	for i, p := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		if err := e.Encode(p.key); err != nil {
			return nil, err
		}
		b.WriteByte(':')
		if err := e.Encode(p.value); err != nil {
			return nil, err
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}
