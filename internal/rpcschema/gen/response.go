package main

// The response plan uses the same compiled refs as the public types. It does
// not load a second schema, merge unrelated branches, or interpret schemas at
// runtime.

import (
	"fmt"
	"sort"
	"strings"
)

const responsePackage = "github.com/codermaybe/ethguard/internal/rpcschema/response"

type responsePlan struct {
	roots   map[string]*ref
	refs    []*ref
	objects map[string]*objectModel
	unions  map[string]*unionModel
	maps    map[string]*mapModel
}

func compileResponsePlan(reg *registry, roots map[string]*ref) *responsePlan {
	p := &responsePlan{roots: map[string]*ref{}, objects: map[string]*objectModel{}, unions: map[string]*unionModel{}, maps: map[string]*mapModel{}}
	for _, obj := range reg.objects {
		if !obj.request {
			p.objects[obj.name] = obj
		}
	}
	for _, u := range reg.unionList {
		if !u.request {
			p.unions[u.name] = u
		}
	}
	for _, m := range reg.maps {
		if !m.request {
			p.maps[m.name] = m
		}
	}
	seen := map[string]bool{}
	var visit func(*ref)
	visit = func(r *ref) {
		if r == nil || seen[r.parser] {
			return
		}
		seen[r.parser] = true
		p.refs = append(p.refs, r)
		if r.pointer {
			visit(r.inner)
			return
		}
		switch r.kind {
		case refObject:
			for _, f := range p.objects[r.typeName].fields {
				visit(f.ref)
			}
		case refUnion:
			for _, b := range p.unions[r.typeName].branches {
				visit(b.ref)
			}
		case refMap:
			visit(p.maps[r.typeName].elem)
		case refArray:
			visit(r.elem)
		}
	}
	methods := make([]string, 0, len(roots))
	for method, root := range roots {
		if root.response {
			methods = append(methods, method)
		}
	}
	sort.Strings(methods)
	for _, method := range methods {
		p.roots[method] = roots[method]
		visit(roots[method])
	}
	return p
}

func responseName(r *ref, prefix string) string {
	return prefix + strings.TrimPrefix(r.parser, "parse")
}

func expandedBranches(n *schema) []*schema {
	branches := append([]*schema(nil), n.branches...)
	if len(n.properties) != 0 {
		for i, b := range branches {
			branches[i] = mergeBranch(n, b)
		}
	}
	return branches
}

// Compare boundaries only on the intersection of the two accepted domains.
// In particular, disjoint element kinds make arrays overlap only at [], where
// neither branch contains a member that could be classified differently.
func sameBoundaryOnOverlap(a, b *schema) bool {
	if jsonKinds(a)&jsonKinds(b) == 0 || projectionKeepsBranch(a, b) {
		return true
	}
	if a.typeVal == "array" && b.typeVal == "array" {
		return sameBoundaryOnOverlap(a.items, b.items)
	}
	if a.typeVal == "object" && b.typeVal == "object" && len(a.branches) == 0 && len(b.branches) == 0 {
		if len(a.properties) != len(b.properties) || len(a.patternProperties) != len(b.patternProperties) {
			return false
		}
		for _, left := range a.properties {
			found := false
			for _, right := range b.properties {
				if left.name == right.name {
					found = sameBoundaryOnOverlap(left.schema, right.schema)
					break
				}
			}
			if !found {
				return false
			}
		}
		for i, left := range a.patternProperties {
			right := b.patternProperties[i]
			if left.name != right.name || !sameBoundaryOnOverlap(left.schema, right.schema) {
				return false
			}
		}
		return true
	}
	// Scalar alternatives have no object-member boundary to disagree on.
	return a.typeVal != "object" && a.typeVal != "array" && b.typeVal != "object" && b.typeVal != "array" && len(a.branches) == 0 && len(b.branches) == 0
}

func validateResponseBoundary(n *schema, path string) error {
	if n.compKind != "anyOf" {
		return nil
	}
	branches := expandedBranches(n)
	for i, a := range branches {
		for j := i + 1; j < len(branches); j++ {
			if !sameBoundaryOnOverlap(a, branches[j]) {
				return fmt.Errorf("spec: %s: anyOf branches %d and %d do not have a proven common response boundary on overlapping inputs", path, i, j)
			}
		}
	}
	return nil
}

// Kind and required singleton discriminators survive all permitted native
// representation changes. Other compositions keep original decoded strings.
func stableBranchRepresentation(n *schema) bool {
	branches := expandedBranches(n)
	for i, a := range branches {
		for j := i + 1; j < len(branches); j++ {
			b := branches[j]
			if !projectionKeepsBranch(a, b) {
				return false
			}
		}
	}
	return true
}

type prefixBound struct{ bytes, indexes int }

func (p *responsePlan) prefixBounds(r *ref, at prefixBound) []prefixBound {
	if r.pointer {
		return p.prefixBounds(r.inner, at)
	}
	var out []prefixBound
	switch r.kind {
	case refObject:
		out = append(out, at)
		for _, field := range p.objects[r.typeName].fields {
			escaped := strings.NewReplacer("~", "~0", "/", "~1").Replace(field.json)
			out = append(out, p.prefixBounds(field.ref, prefixBound{at.bytes + 1 + len(escaped), at.indexes})...)
		}
	case refArray:
		out = append(out, p.prefixBounds(r.elem, prefixBound{at.bytes + 1, at.indexes + 1})...)
	case refUnion:
		for _, b := range p.unions[r.typeName].branches {
			out = append(out, p.prefixBounds(b.ref, at)...)
		}
	case refMap:
		// Current result roots have no dictionaries. A fixed prefix budget
		// cannot cover an arbitrary declared key without a separate wire term.
		out = append(out, prefixBound{-1, 0})
	}
	return out
}
