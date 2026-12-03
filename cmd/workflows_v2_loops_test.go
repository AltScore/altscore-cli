package cmd

import "testing"

func loopTestEdges() []map[string]any {
	return []map[string]any{
		{"from": "start", "to": "consulta"},
		{"from": "consulta", "to": "bucle"},
		{"from": "bucle", "to": "fin", "sourceHandle": "exit"},
		{"from": "bucle", "to": "espera", "sourceHandle": "repeat"},
		{"from": "espera", "to": "consulta"},
	}
}

func TestLoopBackEdgesFindsTheRepeatReturn(t *testing.T) {
	back := loopBackEdges([]map[string]any{{"ref": "bucle", "type": "loop"}}, loopTestEdges())
	if len(back) != 1 || !back[4] {
		t.Fatalf("want only edge 4 (espera->consulta) as back edge, got %v", back)
	}
}

func TestLoopBackEdgesIgnoredWithoutALoopNode(t *testing.T) {
	if back := loopBackEdges([]map[string]any{{"ref": "consulta", "type": "http"}}, loopTestEdges()); back != nil {
		t.Fatalf("a graph without a loop node keeps its cycle, got %v", back)
	}
}

func TestTopologicalOrderAcceptsALoopAndKeepsRefusingAPlainCycle(t *testing.T) {
	tasks := []map[string]any{
		{"ref": "consulta", "type": "http"},
		{"ref": "bucle", "type": "loop"},
		{"ref": "espera", "type": "wait"},
	}
	order, err := topologicalTaskOrder(tasks, loopTestEdges())
	if err != nil {
		t.Fatalf("loop graph must order: %v", err)
	}
	if len(order) != 3 || order[0] != 0 || order[1] != 1 || order[2] != 2 {
		t.Fatalf("unexpected order %v", order)
	}

	plain := []map[string]any{{"ref": "a", "type": "http"}, {"ref": "b", "type": "http"}}
	cycle := []map[string]any{{"from": "a", "to": "b"}, {"from": "b", "to": "a"}}
	if _, err := topologicalTaskOrder(plain, cycle); err == nil {
		t.Fatal("a cycle without a loop node must still be refused")
	}
}

func TestLayoutPutsTheLoopBodyInColumns(t *testing.T) {
	nodes := []map[string]any{
		{"nodeId": "start", "type": "start"},
		{"nodeId": "consulta", "type": "http"},
		{"nodeId": "bucle", "type": "loop"},
		{"nodeId": "espera", "type": "wait"},
		{"nodeId": "fin", "type": "end"},
	}
	edges := []map[string]any{}
	for _, e := range loopTestEdges() {
		edges = append(edges, map[string]any{"sourceNodeId": e["from"], "targetNodeId": e["to"], "sourceHandle": e["sourceHandle"]})
	}
	autoLayoutNodes(nodes, edges)
	x := func(i int) float64 {
		pos, _ := nodes[i]["position"].(map[string]float64)
		return pos["x"]
	}
	if !(x(0) < x(1) && x(1) < x(2) && x(2) < x(3)) {
		t.Fatalf("start, consulta, bucle, espera must advance left to right: %v", nodes)
	}
}

func TestTopologicalOrderRefusesAPlainCycleNextToAValidLoop(t *testing.T) {
	tasks := []map[string]any{
		{"ref": "consulta", "type": "http"},
		{"ref": "bucle", "type": "loop"},
		{"ref": "espera", "type": "wait"},
		{"ref": "a", "type": "http"},
		{"ref": "b", "type": "http"},
	}
	edges := append(loopTestEdges(),
		map[string]any{"from": "fin", "to": "a"},
		map[string]any{"from": "a", "to": "b"},
		map[string]any{"from": "b", "to": "a"},
	)
	if back := loopBackEdges(tasks, edges); len(back) != 1 || !back[4] {
		t.Fatalf("only the loop's return is a back edge, got %v", back)
	}
	if _, err := topologicalTaskOrder(tasks, edges); err == nil {
		t.Fatal("the a<->b cycle has no loop node and must still be refused locally")
	}
}
