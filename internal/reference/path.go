package reference

// PathNode identifies an already validated header. Content suppliers do not
// vote: only a current source observation and its verified parent path do.
type PathNode struct {
	Number           uint64
	Hash, ParentHash string
}

// HighestSupported is shared by one-shot reference reads and continuous head
// tracking. The caller supplies one verified, tip-first path per member. Time,
// session validity, object validation and missing-parent acquisition belong to
// the respective driver. Duplicate members and repeated nodes never add votes.
func HighestSupported[N any, K comparable](members []string, required int, path func(string) []N, identity func(N) (K, uint64)) (N, bool) {
	var zero N
	if required < 1 {
		return zero, false
	}
	counts := make(map[K]int)
	nodes := make(map[K]N)
	heights := make(map[K]uint64)
	sources := make(map[string]bool, len(members))
	for _, member := range members {
		if member == "" || sources[member] {
			continue
		}
		sources[member] = true
		seen := make(map[K]bool)
		for _, node := range path(member) {
			hash, height := identity(node)
			if seen[hash] {
				continue
			}
			seen[hash] = true
			counts[hash]++
			nodes[hash], heights[hash] = node, height
		}
	}
	var best N
	var height uint64
	found := false
	for hash, count := range counts {
		if count >= required && (!found || heights[hash] > height) {
			best, height, found = nodes[hash], heights[hash], true
		}
	}
	return best, found
}

// Path walks only known, consecutive parent edges. A missing parent ends the
// partial path; it never grants support to an object merely because its height
// is lower. All nodes must have been validated before entering objects.
func Path(tip PathNode, objects map[string]PathNode) []PathNode {
	path := []PathNode{tip}
	for tip.Number > 0 {
		parent, ok := objects[tip.ParentHash]
		if !ok || parent.Number != tip.Number-1 {
			break
		}
		path = append(path, parent)
		tip = parent
	}
	return path
}
