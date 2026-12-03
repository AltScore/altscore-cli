package cmd

// Loops (HQ-2336): a cycle is allowed only through a loop node (type "loop"), whose
// "repeat" path ends in an edge back to an earlier node. Borrower Central owns the loop
// rules (apply runs its graph oracle, which reports LOOP_* findings); the CLI only needs
// the FORWARD graph -- every edge but the back edges -- to order tasks, lay out the canvas
// and reason about ancestry, all of which assume a DAG.

// specHasLoopNode reports whether any node of the graph is a loop node.
func specHasLoopNode(nodes []map[string]any) bool {
	for _, n := range nodes {
		if t, _ := n["type"].(string); t == "loop" {
			return true
		}
	}
	return false
}

// loopBackEdges returns the indexes (into edges) of the edges that close a cycle, found by
// a depth-first walk from the graph's roots: nodes in authored order (as Borrower Central
// walks them), then any endpoint the node list does not name. Only a cycle that runs
// through a loop node gives up its closing edge: any other cycle keeps its edges, so the
// ordering still rejects it locally, as it does for a graph without a loop node.
func loopBackEdges(nodes []map[string]any, edges []map[string]any) map[int]bool {
	if !specHasLoopNode(nodes) {
		return nil
	}
	type out struct {
		idx int
		to  string
	}
	adjacency := map[string][]out{}
	order := []string{}
	seen := map[string]bool{}
	incoming := map[string]bool{}
	isLoop := map[string]bool{}
	note := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			order = append(order, id)
		}
	}
	for _, n := range nodes {
		id, _ := n["nodeId"].(string)
		if id == "" {
			id = localRef(n, "")
		}
		note(id)
		if t, _ := n["type"].(string); t == "loop" {
			isLoop[id] = true
		}
	}
	for i, e := range edges {
		from, to := edgeEndpoints(e)
		if from == "" || to == "" {
			continue
		}
		note(from)
		note(to)
		adjacency[from] = append(adjacency[from], out{i, to})
		incoming[to] = true
	}
	roots := make([]string, 0, len(order))
	for _, id := range order {
		if !incoming[id] {
			roots = append(roots, id)
		}
	}
	for _, id := range order {
		if incoming[id] {
			roots = append(roots, id)
		}
	}

	back := map[int]bool{}
	state := map[string]int{} // 1 on the stack, 2 done
	depth := map[string]int{} // position on the stack while state is 1
	type frame struct {
		node string
		next int
	}
	for _, root := range roots {
		if state[root] != 0 {
			continue
		}
		stack := []frame{{root, 0}}
		state[root] = 1
		depth[root] = 0
		for len(stack) > 0 {
			top := &stack[len(stack)-1]
			children := adjacency[top.node]
			if top.next >= len(children) {
				state[top.node] = 2
				stack = stack[:len(stack)-1]
				continue
			}
			child := children[top.next]
			top.next++
			switch state[child.to] {
			case 1:
				// The cycle is the stack from child.to up to here.
				for _, f := range stack[depth[child.to]:] {
					if isLoop[f.node] {
						back[child.idx] = true
						break
					}
				}
			case 0:
				state[child.to] = 1
				depth[child.to] = len(stack)
				stack = append(stack, frame{child.to, 0})
			}
		}
	}
	return back
}

// forwardEdges drops the back edges; with none it returns edges unchanged.
func forwardEdges(edges []map[string]any, back map[int]bool) []map[string]any {
	if len(back) == 0 {
		return edges
	}
	out := make([]map[string]any, 0, len(edges))
	for i, e := range edges {
		if !back[i] {
			out = append(out, e)
		}
	}
	return out
}
