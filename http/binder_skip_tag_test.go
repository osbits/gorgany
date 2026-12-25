package http

import (
	"net/url"
	"testing"
)

// The request binders read `json` (JSON bodies) and `scheme` (query strings and multipart
// forms) tags themselves rather than through encoding/json, and they used to treat the tag
// `-` as the literal wire name "-". A field tagged `json:"-"` to keep it out of client
// input was therefore bindable from any body carrying the key "-".

type bindSkipProfile struct {
	Role string `json:"role" scheme:"role"`
}

type bindSkipOwnership struct {
	OwnerID int `json:"owner_id" scheme:"owner_id"`
}

// Exported: a nil embedded pointer of unexported type cannot be allocated through
// reflection, so its fields are skipped rather than bound.
type BindSkipMeta struct {
	Note string `json:"note" scheme:"note"`
}

type bindSkipDto struct {
	Name string `json:"name" scheme:"name"`

	// Never bound from a request.
	IsAdmin bool `json:"-" scheme:"-"`

	// Bound under the literal name "-".
	Dash string `json:"-," scheme:"-,"`

	// No name part, so the default name applies rather than the empty key.
	DisplayName string `json:",omitempty" scheme:",omitempty"`

	// Shadows the embedded profile's Role by Go name; must not receive its value.
	Role string `json:"-" scheme:"-"`
	bindSkipProfile

	// An embed tagged `-` contributes none of its fields.
	bindSkipOwnership `json:"-" scheme:"-"`

	// A nil embedded pointer is allocated when one of its fields is bound.
	*BindSkipMeta
}

func assertBindSkipDto(t *testing.T, got bindSkipDto) {
	t.Helper()

	if got.Name != "ann" {
		t.Errorf("Name = %q, want %q", got.Name, "ann")
	}
	if got.IsAdmin {
		t.Error("IsAdmin was bound from the request; a field tagged `-` must never be")
	}
	if got.Dash != "dash" {
		t.Errorf("Dash = %q, want %q (a `-,` tag names the field \"-\")", got.Dash, "dash")
	}
	if got.DisplayName != "Ann" {
		t.Errorf("DisplayName = %q, want %q (an empty name part falls back to the default)",
			got.DisplayName, "Ann")
	}
	if got.Role != "" {
		t.Errorf("Role = %q; the outer `-` field received the embedded field's value", got.Role)
	}
	if got.bindSkipProfile.Role != "editor" {
		t.Errorf("bindSkipProfile.Role = %q, want %q", got.bindSkipProfile.Role, "editor")
	}
	if got.OwnerID != 0 {
		t.Errorf("OwnerID = %d; a field of an embed tagged `-` was bound", got.OwnerID)
	}
	if got.BindSkipMeta == nil || got.Note != "hi" {
		t.Errorf("BindSkipMeta = %+v, want Note %q", got.BindSkipMeta, "hi")
	}
}

func TestJsonParser_HonoursSkipTag(t *testing.T) {
	req := createJSONRequest(t, map[string]any{
		"name":        "ann",
		"-":           "dash",
		"isAdmin":     true,
		"IsAdmin":     true,
		"is_admin":    true,
		"displayName": "Ann",
		"role":        "editor",
		"owner_id":    7,
		"note":        "hi",
	})
	parser := &JsonParser{message: &jsonMockHttpMessage{req: req}}

	var got bindSkipDto
	if err := parser.Parse(&got); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	assertBindSkipDto(t, got)
}

func TestQueryParser_HonoursSkipTag(t *testing.T) {
	req := createQueryRequest(t, url.Values{
		"name":        {"ann"},
		"-":           {"dash"},
		"isAdmin":     {"true"},
		"displayName": {"Ann"},
		"role":        {"editor"},
		"owner_id":    {"7"},
		"note":        {"hi"},
	})
	parser := &QueryParser{message: &queryMockHttpMessage{req: req}}

	var got bindSkipDto
	if err := parser.Parse(&got); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	assertBindSkipDto(t, got)
}

func TestMultipartParser_HonoursSkipTag(t *testing.T) {
	req := createMultipartForm(t, map[string]any{
		"name":        "ann",
		"-":           "dash",
		"isAdmin":     "true",
		"displayName": "Ann",
		"role":        "editor",
		"owner_id":    "7",
		"note":        "hi",
	}, nil)
	parser := &MultipartParser{message: &mockHttpMessage{req: req}}

	var got bindSkipDto
	if err := parser.Parse(&got); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	assertBindSkipDto(t, got)
}

// A DTO accepted both as a query string and as a JSON body must bind each through its own
// tag. The field map cache used to be keyed by type alone, so whichever parser ran first
// decided the field names for both.
type bindSkipCrossTagDto struct {
	Role string `json:"-" scheme:"role"`
}

func TestBinderFieldMapsAreCachedPerTag(t *testing.T) {
	query := &QueryParser{message: &queryMockHttpMessage{
		req: createQueryRequest(t, url.Values{"role": {"admin"}}),
	}}
	var fromQuery bindSkipCrossTagDto
	if err := query.Parse(&fromQuery); err != nil {
		t.Fatalf("query Parse: %v", err)
	}
	if fromQuery.Role != "admin" {
		t.Fatalf("query binding: Role = %q, want %q", fromQuery.Role, "admin")
	}

	body := &JsonParser{message: &jsonMockHttpMessage{
		req: createJSONRequest(t, map[string]any{"role": "admin"}),
	}}
	var fromBody bindSkipCrossTagDto
	if err := body.Parse(&fromBody); err != nil {
		t.Fatalf("JSON Parse: %v", err)
	}
	if fromBody.Role != "" {
		t.Errorf("JSON binding: Role = %q; the JSON parser used the query parser's field map", fromBody.Role)
	}
}

// A struct that embeds a pointer to its own type must not send the field-map walk into
// unbounded recursion.
type bindSkipSelfEmbedding struct {
	Name                   string `json:"name"`
	*bindSkipSelfEmbedding        //nolint:unused // the test is about it
}

func TestBinderSelfEmbeddingTerminates(t *testing.T) {
	parser := &JsonParser{message: &jsonMockHttpMessage{
		req: createJSONRequest(t, map[string]any{"name": "x"}),
	}}
	var got bindSkipSelfEmbedding
	if err := parser.Parse(&got); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.Name != "x" {
		t.Errorf("Name = %q, want %q", got.Name, "x")
	}
}
