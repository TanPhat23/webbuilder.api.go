package figma

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func loadFixture(t *testing.T, name string) (json.RawMessage, Node) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var n Node
	if err := json.Unmarshal(raw, &n); err != nil {
		t.Fatal(err)
	}
	return raw, n
}

// The editor's tests/figma-vector.test.ts asserts the same ids on the same file.
func TestWalkIconsFixture(t *testing.T) {
	_, root := loadFixture(t, "icons.json")
	got := Walk(root)
	if want := []string{"2:1", "2:3", "2:7"}; !reflect.DeepEqual(got.VectorIDs, want) {
		t.Errorf("VectorIDs = %v, want %v", got.VectorIDs, want)
	}
	if want := []string{"abc123"}; !reflect.DeepEqual(got.ImageRefs, want) {
		t.Errorf("ImageRefs = %v, want %v", got.ImageRefs, want)
	}
	if got.NodeCount != 10 {
		t.Errorf("NodeCount = %d, want 10", got.NodeCount)
	}
}

func TestRootIsNeverVectorLike(t *testing.T) {
	root := Node{ID: "1:1", Type: "VECTOR"}
	if got := Walk(root); len(got.VectorIDs) != 0 {
		t.Errorf("VectorIDs = %v", got.VectorIDs)
	}
}

func TestHiddenImageFillsAreIgnored(t *testing.T) {
	hidden := false
	root := Node{ID: "1:1", Type: "FRAME", Fills: []Paint{{Type: "IMAGE", ImageRef: "x", Visible: &hidden}}}
	if got := Walk(root); len(got.ImageRefs) != 0 {
		t.Errorf("ImageRefs = %v", got.ImageRefs)
	}
}
