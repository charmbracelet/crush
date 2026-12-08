// Package delegation projects the flat dispatch data the UI already has
// into a parent/child hierarchy it can render later. It is pure: no
// Bubble Tea, no styles, no I/O.
package delegation

import "time"

// Status is what one dispatched subagent is doing, copied into this
// package so the projection stays free of UI dependencies.
//
// The chat package already defines a DispatchStatus, and importing it
// would not create an import cycle. It is not reused here because
// internal/ui/chat transitively imports the styles and lipgloss packages,
// which would drag rendering dependencies into a package that is meant to
// stay pure. Keep the fields in sync with chat.DispatchStatus.
type Status struct {
	Label    string
	Running  bool
	Started  time.Time
	Finished time.Time
}

// Input is one dispatch as the UI knows it: the subagent session, the
// session that launched it, and its current status.
type Input struct {
	// SessionID identifies the subagent session. Empty IDs are skipped.
	SessionID string
	// ParentSessionID links the subagent to the session that dispatched
	// it. When it names a session that is not in the input, the node is
	// treated as a root.
	ParentSessionID string
	// Label is the human-facing name. When empty, Status.Label is used.
	Label string
	// Status is the dispatch's current state.
	Status Status
}

// Node is one dispatch in the projected tree.
type Node struct {
	SessionID string
	Label     string
	// Depth is 0 for roots and parent.Depth+1 otherwise.
	Depth    int
	Status   Status
	Parent   *Node
	Children []*Node

	reachable bool
}

// Tree is the projected forest plus a lookup by session ID.
type Tree struct {
	// Roots are the dispatches with no parent in the input, in input
	// order.
	Roots []*Node
	// ByID indexes every node by session ID.
	ByID map[string]*Node
}

// Project assembles a forest from a flat list of dispatches.
//
// Ordering is stable: siblings and roots keep their input order. A child
// that names an absent parent, or itself, becomes a root. A parent cycle
// is broken at its earliest node in input order, which is promoted to a
// root. Duplicate session IDs keep their first occurrence. The input is
// never mutated.
func Project(inputs []Input) Tree {
	byID := make(map[string]*Node, len(inputs))
	ordered := make([]*Node, 0, len(inputs))
	// kept[i] is the node for inputs[i], or nil when the input was
	// skipped as empty or a duplicate.
	kept := make([]*Node, len(inputs))

	for i, in := range inputs {
		if in.SessionID == "" {
			continue
		}
		if _, seen := byID[in.SessionID]; seen {
			continue
		}
		label := in.Label
		if label == "" {
			label = in.Status.Label
		}
		node := &Node{
			SessionID: in.SessionID,
			Label:     label,
			Status:    in.Status,
		}
		byID[in.SessionID] = node
		ordered = append(ordered, node)
		kept[i] = node
	}

	for i, in := range inputs {
		node := kept[i]
		if node == nil {
			continue
		}
		parent, ok := byID[in.ParentSessionID]
		if !ok || parent == node {
			continue
		}
		node.Parent = parent
		parent.Children = append(parent.Children, node)
	}

	markReachable := func(root *Node) {
		stack := []*Node{root}
		for len(stack) > 0 {
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			n.reachable = true
			stack = append(stack, n.Children...)
		}
	}
	for _, n := range ordered {
		if n.Parent == nil {
			markReachable(n)
		}
	}
	// Any node still unreachable sits in, or below, a parent cycle. Break
	// each cycle at its earliest node by detaching it and promoting it to
	// a root.
	for _, n := range ordered {
		if n.reachable {
			continue
		}
		if n.Parent != nil {
			n.Parent.Children = removeNode(n.Parent.Children, n)
			n.Parent = nil
		}
		markReachable(n)
	}

	var roots []*Node
	for _, n := range ordered {
		if n.Parent == nil {
			roots = append(roots, n)
		}
	}
	var setDepth func(n *Node, depth int)
	setDepth = func(n *Node, depth int) {
		n.Depth = depth
		for _, child := range n.Children {
			setDepth(child, depth+1)
		}
	}
	for _, root := range roots {
		setDepth(root, 0)
	}

	for _, n := range ordered {
		n.reachable = false
	}
	return Tree{Roots: roots, ByID: byID}
}

func removeNode(nodes []*Node, target *Node) []*Node {
	kept := nodes[:0]
	for _, n := range nodes {
		if n != target {
			kept = append(kept, n)
		}
	}
	return kept
}

// Flatten walks the forest in pre-order, parents before children.
func (t Tree) Flatten() []*Node {
	var out []*Node
	var walk func(n *Node)
	walk = func(n *Node) {
		out = append(out, n)
		for _, child := range n.Children {
			walk(child)
		}
	}
	for _, root := range t.Roots {
		walk(root)
	}
	return out
}

// Find returns the node for a session ID.
func (t Tree) Find(sessionID string) (*Node, bool) {
	n, ok := t.ByID[sessionID]
	return n, ok
}

// Depth returns the node's depth, 0 for a root.
func Depth(n *Node) int {
	if n == nil {
		return 0
	}
	return n.Depth
}
