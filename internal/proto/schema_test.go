package proto

import (
	"bytes"
	"testing"
)

// 번호는 공개된 google.ai.generativelanguage.v1beta.Schema 정의를 따른다.
func TestEncodeSchemaMatchesPublicDefinition(t *testing.T) {
	got := EncodeSchema(&SchemaDef{
		Type: TypeObject, Description: "d", Nullable: true, Enum: []string{"e"},
		Items:      &SchemaDef{Type: TypeInteger},
		Properties: map[string]*SchemaDef{"p": {Type: TypeNumber}},
		Required:   []string{"p"},
	})
	want := []byte{
		0x08, 6, // type = OBJECT
		0x1a, 1, 'd', // description = 3
		0x20, 1, // nullable = 4
		0x2a, 1, 'e', // enum = 5
		0x32, 2, 0x08, 3, // items = 6, INTEGER = 3
		0x3a, 7, 0x0a, 1, 'p', 0x12, 2, 0x08, 2, // properties = 7, NUMBER = 2
		0x42, 1, 'p', // required = 8
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("도구 설명 번호가 어긋남\n got %x\nwant %x", got, want)
	}
}
