package twitter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecodeSyndication(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "tests", "testdata", "x_syndication_success.json"))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeSyndication(strings.NewReader(string(data)), "123")
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded.Media) == 0 {
		t.Fatal("expected media")
	}
	if decoded.Media[0].Index != 0 {
		t.Fatalf("unexpected index %d", decoded.Media[0].Index)
	}
	if decoded.Media[0].Type != "image" {
		t.Fatalf("unexpected type %q", decoded.Media[0].Type)
	}
}
