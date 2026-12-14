package sdk_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/rustyrien/ikctl/sdk"
)

const introspectionDisabled = `{"errors":[{"message":"GraphQL introspection has been disabled"}]}`

func resourceObject() sdk.Object {
	return sdk.Object{
		"id": "r1", "name": "vpc", "description": "d", "state": "PROVISIONED", "status": "DONE",
		"createdAt": "2026-01-01T00:00:00Z", "revisionNumber": 3, "resourcesCount": 2,
		"storagePath": "a/b", "labels": []any{"x"}, "variables": []any{map[string]any{"name": "cidr", "value": "10.0.0.0/16"}},
		"template":       map[string]any{"id": "t1", "name": "Dummy VPC"},
		"workerTemplate": map[string]any{"id": "w1", "name": "default"},
		"drift":          map[string]any{"id": "d1", "status": "IN_SYNC"},
		"integrationIds": []any{map[string]any{"id": "i1", "name": "aws"}},
		"parents":        []any{map[string]any{"id": "p1", "name": "env"}},
		"children":       []any{},
	}
}

func TestEditTemplateWithoutIntrospection(t *testing.T) {
	c, _ := newFakeServer(t, func(string, map[string]any) (int, string) { return 200, introspectionDisabled })
	got, err := c.Resources.EditTemplate(context.Background(), resourceObject())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"name": "vpc", "description": "d", "storage_path": "a/b", "labels": []any{"x"},
		"variables":          []any{map[string]any{"name": "cidr", "value": "10.0.0.0/16"}},
		"template_id":        "t1",
		"worker_template_id": "w1", // drift is read-only: no drift_id
		"integration_ids":    []any{"i1"},
		"parents":            []any{"p1"},
		"children":           []any{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EditTemplate =\n%#v\nwant\n%#v", got, want)
	}
}

func TestEditTemplateWithIntrospection(t *testing.T) {
	c, _ := newFakeServer(t, func(q string, vars map[string]any) (int, string) {
		if !strings.Contains(q, "__type") || vars["name"] != "ResourceUpdateInput" {
			t.Errorf("unexpected request %s %v", q, vars)
		}
		return 200, `{"data":{"__type":{"name":"ResourceUpdateInput","kind":"INPUT_OBJECT","inputFields":[
			{"name":"name","type":{"kind":"SCALAR","name":"String"}},
			{"name":"integrationIds","type":{"kind":"LIST","ofType":{"kind":"SCALAR","name":"UUID"}}},
			{"name":"storagePath","type":{"kind":"SCALAR","name":"String"}}]}}}`
	})
	got, err := c.Resources.EditTemplate(context.Background(), resourceObject())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"name": "vpc", "integration_ids": []any{"i1"}, "storage_path": "a/b"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EditTemplate = %#v, want %#v", got, want)
	}
}

func TestCreateTemplate(t *testing.T) {
	tests := []struct {
		name string
		body string
		want map[string]any
	}{
		{"introspection", `{"data":{"__type":{"name":"ResourceCreateInput","kind":"INPUT_OBJECT","inputFields":[
			{"name":"name","type":{"kind":"NON_NULL","ofType":{"kind":"SCALAR","name":"String"}}},
			{"name":"parents","type":{"kind":"LIST","ofType":{"kind":"SCALAR","name":"UUID"}}},
			{"name":"variables","type":{"kind":"SCALAR","name":"JSON"}}]}}}`,
			map[string]any{"name": "", "parents": []any{}, "variables": nil}},
		{"no introspection", introspectionDisabled, map[string]any{"name": "", "description": ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newFakeServer(t, func(string, map[string]any) (int, string) { return 200, tt.body })
			got, err := c.Resources.CreateTemplate(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("CreateTemplate = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestChangedFields(t *testing.T) {
	orig := map[string]any{"name": "a", "count": 1, "labels": []any{"x"}, "gone": "y"}
	edited := map[string]any{"name": "a", "count": 1.0, "labels": []any{"x", "z"}, "new": true}
	got := sdk.ChangedFields(orig, edited)
	want := map[string]any{"labels": []any{"x", "z"}, "new": true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ChangedFields = %#v, want %#v", got, want)
	}
}

func TestParseManifests(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    int
		wantErr string
	}{
		{"two docs and a comment-only doc", "kind: resource\nspec: {name: a}\n---\n# note\n---\nkind: template\nid: x\nspec: {}\n", 2, ""},
		{"missing kind", "spec: {}\n", 0, "missing kind"},
		{"unknown key", "kind: resource\nspecs: {}\n", 0, "unknown field"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ms, err := sdk.ParseManifests([]byte(tt.in))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || len(ms) != tt.want {
				t.Fatalf("got %d manifests, err %v", len(ms), err)
			}
		})
	}
	m := sdk.Manifest{Kind: "resource", ID: "r1", Spec: map[string]any{"name": "a"}}
	data, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	back, err := sdk.ParseManifests(data)
	if err != nil || len(back) != 1 || !reflect.DeepEqual(back[0], m) {
		t.Errorf("round trip = %#v, %v", back, err)
	}
}

func TestToSnake(t *testing.T) {
	for in, want := range map[string]string{"templateId": "template_id", "name": "name", "storage_path": "storage_path", "integrationIds": "integration_ids"} {
		if got := sdk.ToSnake(in); got != want {
			t.Errorf("ToSnake(%q) = %q, want %q", in, got, want)
		}
	}
}
