package component

import (
	"testing"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

func TestDescriptorValidation(t *testing.T) {
	valid := Descriptor{
		ID:           "comments",
		Version:      "1.0.0",
		Dependencies: []ID{"articles"},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid descriptor, got %v", err)
	}

	cases := []struct {
		name string
		desc Descriptor
	}{
		{"missing id", Descriptor{Version: "1.0.0"}},
		{"uppercase id", Descriptor{ID: "Comments", Version: "1.0.0"}},
		{"missing version", Descriptor{ID: "comments"}},
		{"self dependency", Descriptor{ID: "comments", Version: "1.0.0", Dependencies: []ID{"comments"}}},
		{"duplicate dependency", Descriptor{ID: "comments", Version: "1.0.0", Dependencies: []ID{"articles", "articles"}}},
		{"empty dependency", Descriptor{ID: "comments", Version: "1.0.0", Dependencies: []ID{""}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.desc.Validate(); !yerrors.IsCode(err, yerrors.CodeComposition) {
				t.Fatalf("expected CodeComposition for %s, got %v", tc.name, err)
			}
		})
	}
}
