package delegation

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func input(id, parent, label string) Input {
	return Input{
		SessionID:       id,
		ParentSessionID: parent,
		Label:           label,
		Status:          Status{Label: label},
	}
}

func TestProjectNestedAssembly(t *testing.T) {
	t.Parallel()

	inputs := []Input{
		input("root", "", "root"),
		input("child-a", "root", "a"),
		input("child-b", "root", "b"),
		input("grandchild", "child-a", "g"),
	}
	tree := Project(inputs)

	require.Len(t, tree.Roots, 1)
	root := tree.Roots[0]
	require.Equal(t, "root", root.SessionID)
	require.Equal(t, 0, root.Depth)
	require.Equal(t, []string{"child-a", "child-b"}, childIDs(root))

	a, ok := tree.Find("child-a")
	require.True(t, ok)
	require.Equal(t, 1, a.Depth)
	require.Same(t, root, a.Parent)

	g, ok := tree.Find("grandchild")
	require.True(t, ok)
	require.Equal(t, 2, g.Depth)
	require.Same(t, a, g.Parent)
}

func TestProjectMultipleRoots(t *testing.T) {
	t.Parallel()

	tree := Project([]Input{
		input("r1", "", "one"),
		input("r2", "", "two"),
		input("c", "r1", "child"),
	})

	require.Equal(t, []string{"r1", "r2"}, rootIDs(tree))
	require.Equal(t, []string{"r1", "c", "r2"}, flattenedIDs(tree))
}

func TestProjectOrphanBecomesRoot(t *testing.T) {
	t.Parallel()

	tree := Project([]Input{
		input("orphan", "missing-parent", "o"),
		input("kept", "", "k"),
	})

	require.Equal(t, []string{"orphan", "kept"}, rootIDs(tree))
	orphan, ok := tree.Find("orphan")
	require.True(t, ok)
	require.Nil(t, orphan.Parent)
	require.Equal(t, 0, orphan.Depth)
}

func TestProjectSelfParentIsRoot(t *testing.T) {
	t.Parallel()

	tree := Project([]Input{input("self", "self", "s")})

	require.Equal(t, []string{"self"}, rootIDs(tree))
	require.Empty(t, tree.Roots[0].Children)
}

func TestProjectBreaksParentCycle(t *testing.T) {
	t.Parallel()

	tree := Project([]Input{
		input("a", "b", "a"),
		input("b", "a", "b"),
	})

	require.Equal(t, []string{"a"}, rootIDs(tree))
	a, _ := tree.Find("a")
	b, _ := tree.Find("b")
	require.Equal(t, 0, a.Depth)
	require.Equal(t, 1, b.Depth)
	require.Same(t, a, b.Parent)
}

func TestProjectOrderingStability(t *testing.T) {
	t.Parallel()

	inputs := []Input{
		input("p", "", "p"),
		input("z", "p", "z"),
		input("y", "p", "y"),
		input("x", "p", "x"),
	}
	tree := Project(inputs)
	p, _ := tree.Find("p")
	require.Equal(t, []string{"z", "y", "x"}, childIDs(p))

	// Projecting again yields the same order.
	again := Project(inputs)
	p2, _ := again.Find("p")
	require.Equal(t, []string{"z", "y", "x"}, childIDs(p2))
}

func TestProjectSkipsEmptyAndDuplicateIDs(t *testing.T) {
	t.Parallel()

	tree := Project([]Input{
		input("", "", "empty"),
		input("dup", "", "first"),
		input("dup", "", "second"),
	})

	require.Equal(t, []string{"dup"}, rootIDs(tree))
	n, ok := tree.Find("dup")
	require.True(t, ok)
	require.Equal(t, "first", n.Label)
}

func TestProjectUsesStatusLabelFallback(t *testing.T) {
	t.Parallel()

	tree := Project([]Input{{
		SessionID: "s",
		Status:    Status{Label: "from-status", Running: true},
	}})

	n, ok := tree.Find("s")
	require.True(t, ok)
	require.Equal(t, "from-status", n.Label)
	require.True(t, n.Status.Running)
}

func TestProjectDoesNotMutateInput(t *testing.T) {
	t.Parallel()

	inputs := []Input{
		input("a", "", "a"),
		input("b", "a", "b"),
	}
	before := append([]Input(nil), inputs...)
	Project(inputs)
	require.Equal(t, before, inputs)
}

func TestProjectStatusTimes(t *testing.T) {
	t.Parallel()

	start := time.Unix(100, 0)
	finish := time.Unix(200, 0)
	tree := Project([]Input{{
		SessionID: "s",
		Status:    Status{Started: start, Finished: finish},
	}})

	n, _ := tree.Find("s")
	require.Equal(t, start, n.Status.Started)
	require.Equal(t, finish, n.Status.Finished)
}

func TestTreeFindMissing(t *testing.T) {
	t.Parallel()

	tree := Project(nil)
	_, ok := tree.Find("nope")
	require.False(t, ok)
	require.Empty(t, tree.Roots)
}

func TestDepthHelper(t *testing.T) {
	t.Parallel()

	tree := Project([]Input{
		input("a", "", "a"),
		input("b", "a", "b"),
	})

	b, _ := tree.Find("b")
	require.Equal(t, 1, Depth(b))
	require.Equal(t, 0, Depth(nil))
}

func TestFlattenEmpty(t *testing.T) {
	t.Parallel()

	var tree Tree
	require.Empty(t, tree.Flatten())
}

func childIDs(n *Node) []string {
	ids := make([]string, len(n.Children))
	for i, c := range n.Children {
		ids[i] = c.SessionID
	}
	return ids
}

func rootIDs(t Tree) []string {
	ids := make([]string, len(t.Roots))
	for i, r := range t.Roots {
		ids[i] = r.SessionID
	}
	return ids
}

func flattenedIDs(t Tree) []string {
	nodes := t.Flatten()
	ids := make([]string, len(nodes))
	for i, n := range nodes {
		ids[i] = n.SessionID
	}
	return ids
}
