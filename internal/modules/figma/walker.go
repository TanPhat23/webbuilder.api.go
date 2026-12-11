package figma

// Node is the subset of a Figma node the backend needs. The editor reads the
// full document; the server only counts nodes and finds assets.
type Node struct {
	ID         string  `json:"id"`
	Type       string  `json:"type"`
	Visible    *bool   `json:"visible"`
	LayoutMode string  `json:"layoutMode"`
	Fills      []Paint `json:"fills"`
	Children   []Node  `json:"children"`
}

type Paint struct {
	Type     string `json:"type"`
	Visible  *bool  `json:"visible"`
	ImageRef string `json:"imageRef"`
}

func isShown(v *bool) bool { return v == nil || *v }

var (
	vectorPrimitives = map[string]bool{"VECTOR": true, "BOOLEAN_OPERATION": true, "STAR": true, "REGULAR_POLYGON": true}
	vectorContainers = map[string]bool{"GROUP": true, "FRAME": true, "COMPONENT": true, "INSTANCE": true}
)

// IsVectorLike mirrors isVectorLike in the editor
// (apps/editor/src/features/editor/lib/figma/isVectorLike.ts). Change both together.
func IsVectorLike(n Node) bool {
	if vectorPrimitives[n.Type] {
		return true
	}
	if !vectorContainers[n.Type] || (n.LayoutMode != "" && n.LayoutMode != "NONE") {
		return false
	}
	shown := 0
	for _, c := range n.Children {
		if !isShown(c.Visible) {
			continue
		}
		if !IsVectorLike(c) {
			return false
		}
		shown++
	}
	return shown > 0
}

type WalkResult struct {
	NodeCount int
	ImageRefs []string
	VectorIDs []string
}

func countNodes(n Node) int {
	total := 1
	for _, c := range n.Children {
		total += countNodes(c)
	}
	return total
}

// Walk collects what the import must fetch: image fills, and the outermost
// vector-like nodes (rendered as one PNG each, so it doesn't descend into them).
func Walk(root Node) WalkResult {
	r := WalkResult{NodeCount: countNodes(root)}
	seen := map[string]bool{}
	var visit func(n Node, isRoot bool)
	visit = func(n Node, isRoot bool) {
		if !isShown(n.Visible) {
			return
		}
		if !isRoot && IsVectorLike(n) {
			r.VectorIDs = append(r.VectorIDs, n.ID)
			return
		}
		for _, p := range n.Fills {
			if p.Type == "IMAGE" && p.ImageRef != "" && isShown(p.Visible) && !seen[p.ImageRef] {
				seen[p.ImageRef] = true
				r.ImageRefs = append(r.ImageRefs, p.ImageRef)
			}
		}
		for _, c := range n.Children {
			visit(c, false)
		}
	}
	visit(root, true)
	return r
}
