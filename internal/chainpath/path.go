package chainpath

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
	type support struct {
		node       N
		height     uint64
		votes      int
		lastMember int
	}
	byHash := make(map[K]support)
	sources := make(map[string]bool, len(members))
	for i, member := range members {
		if member == "" || sources[member] {
			continue
		}
		sources[member] = true
		// Each member's entire path is visited together. Its index therefore
		// distinguishes a repeat on this path from another member's vote.
		for _, node := range path(member) {
			hash, height := identity(node)
			previous, seen := byHash[hash]
			if seen && previous.lastMember == i {
				continue
			}
			byHash[hash] = support{node: node, height: height, votes: previous.votes + 1, lastMember: i}
		}
	}
	var best N
	var height uint64
	found := false
	for _, candidate := range byHash {
		if candidate.votes >= required && (!found || candidate.height > height) {
			best, height, found = candidate.node, candidate.height, true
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
