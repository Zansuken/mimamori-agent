package mask

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The server masks a note its member types with the same patterns (MIM-253, decision 0132): apps/app/test/mask.test.ts
// reads this file too.
func TestTextMatchesTheServersMasker(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/contract/masks.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name string   `json:"name"`
		In   []string `json:"in"`
		Out  string   `json:"out"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("%d cases, %v", len(cases), err)
	}
	for _, tc := range cases {
		if got := Text(strings.Join(tc.In, "")); got != tc.Out {
			t.Errorf("%s: %q, want %q", tc.Name, got, tc.Out)
		}
	}
}
