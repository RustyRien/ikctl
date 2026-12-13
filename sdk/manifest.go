package sdk

import (
	"bytes"
	"fmt"
	"regexp"

	"sigs.k8s.io/yaml"
)

// Manifest is an object definition in YAML or JSON:
//
//	kind: resource
//	id: <optional: the object to update>
//	spec:
//	  name: my-resource
//	  template_id: ...
//
// Spec holds the GraphQL create/update input. Top-level keys may be
// snake_case or camelCase.
type Manifest struct {
	Kind string         `json:"kind"`
	ID   string         `json:"id,omitempty"`
	Spec map[string]any `json:"spec"`
}

// Marshal renders the manifest as YAML.
func (m Manifest) Marshal() ([]byte, error) { return yaml.Marshal(m) }

var docSeparator = regexp.MustCompile(`(?m)^---\s*$`)

// ParseManifests parses one or more YAML or JSON documents separated by "---".
// Empty documents and comments are skipped; unknown top-level keys and
// documents without a kind are rejected.
func ParseManifests(data []byte) ([]Manifest, error) {
	var out []Manifest
	for i, doc := range docSeparator.Split(string(data), -1) {
		if len(bytes.TrimSpace(stripComments([]byte(doc)))) == 0 {
			continue
		}
		var m Manifest
		if err := yaml.UnmarshalStrict([]byte(doc), &m); err != nil {
			return nil, fmt.Errorf("document %d: %w", i+1, err)
		}
		if m.Kind == "" {
			return nil, fmt.Errorf("document %d: missing kind", i+1)
		}
		out = append(out, m)
	}
	return out, nil
}

// stripComments drops full-line YAML comments.
func stripComments(doc []byte) []byte {
	var b bytes.Buffer
	for line := range bytes.Lines(doc) {
		if t := bytes.TrimSpace(line); len(t) > 0 && t[0] == '#' {
			continue
		}
		b.Write(line)
	}
	return b.Bytes()
}
