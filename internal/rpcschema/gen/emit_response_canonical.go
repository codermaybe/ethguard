package main

import (
	"encoding/json"

	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/dave/jennifer/jen"
)

// Method roots retain their array, nullable and union contracts. Every writer
// uses the same refs, ordered fields and representation as typed parsing.
func emitCanonicalResults(f *jen.File, p *responsePlan) {
	methods := responseMethodNames(p)
	f.Comment("CanonicalResult validates the declared result shape and returns independently owned canonical JSON, permitting and removing undeclared members. The caller supplies an immutable jsonsafe-checked view; protocol and request validation remain the caller's responsibility.")
	f.Func().Id("CanonicalResult").Params(jen.Id("method").String(), valueParameter()).Params(jen.Qual("encoding/json", "RawMessage"), jen.Error()).BlockFunc(func(g *jen.Group) {
		g.Switch(jen.Id("method")).BlockFunc(func(s *jen.Group) {
			for _, method := range methods {
				s.Case(jen.Lit(method)).Block(jen.Return(jen.Id("canonicalResult" + methodCamel(method)).Call(jen.Id("input"))))
			}
		})
		g.Return(jen.Nil(), errorf("no generated result schema for %q", jen.Id("method")))
	})
	for _, method := range methods {
		emitCanonicalEntry(f, "canonicalResult"+methodCamel(method), p.roots[method])
	}
}

func (p *responsePlan) reachableRefs(names ...string) []*ref {
	seen := map[string]bool{}
	var out []*ref
	var visit func(*ref)
	visit = func(r *ref) {
		if seen[r.parser] {
			return
		}
		seen[r.parser] = true
		out = append(out, r)
		if r.pointer {
			visit(r.inner)
			return
		}
		switch r.kind {
		case refObject:
			for _, field := range p.objects[r.typeName].fields {
				visit(field.ref)
			}
		case refUnion:
			for _, branch := range p.unions[r.typeName].branches {
				visit(branch.ref)
			}
		case refArray:
			visit(r.elem)
		case refMap:
			visit(p.maps[r.typeName].elem)
		}
	}
	for _, r := range p.refs {
		if r.pointer {
			continue
		}
		for _, name := range names {
			if r.typeName == name {
				visit(r)
				break
			}
		}
	}
	return out
}

func emitCanonicalEntry(f *jen.File, name string, r *ref) {
	f.Commentf("%s validates the complete concrete official shape, permits and removes unknown members, and returns independently owned canonical JSON. The caller supplies an immutable jsonsafe-checked view; this is not protocol validation.", name)
	f.Comment("Removing fields preserves the checked input's depth, member and value limits. Canonical string encoding can grow, so the measured output has its own byte limit before allocation.")
	f.Func().Id(name).Params(valueParameter()).Params(jen.Qual("encoding/json", "RawMessage"), jen.Error()).Block(
		jen.If(jen.Err().Op(":=").Id(responseName(r, "validate")).Call(jen.Id("input"), jen.True()), jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Nil(), jen.Err())),
		jen.Var().Id("out").Id("projectionBuffer"),
		jen.If(jen.Err().Op(":=").Id(responseName(r, "canonical")).Call(jen.Id("input"), jen.Op("&").Id("out"), jen.False()), jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Nil(), jen.Err())),
		jen.If(jen.Int64().Call(jen.Id("out").Dot("size")).Op(">").Qual(safePackage, "MaxBodyBytes")).Block(jen.Return(jen.Nil(), jen.Qual(safePackage, "ErrTooLarge"))),
		jen.Id("out").Dot("bytes").Op("=").Make(jen.Index().Byte(), jen.Lit(0), jen.Id("out").Dot("size")),
		jen.If(jen.Err().Op(":=").Id(responseName(r, "canonical")).Call(jen.Id("input"), jen.Op("&").Id("out"), jen.False()), jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Nil(), jen.Err())),
		jen.Return(jen.Id("out").Dot("bytes"), jen.Nil()),
	)
}

func canonicalFieldKey(name string) json.RawMessage {
	key, err := codec.MarshalNoEscape(name)
	if err != nil {
		panic(err) // A Go string is always encodable as a JSON property name.
	}
	return key
}

func emitCanonicalScalar(g *jen.Group, r *ref) {
	if r.native == "bool" {
		g.Return(jen.Id("out").Dot("append").Call(jen.Id("input").Dot("Raw").Call()))
		return
	}
	if r.native != "Number" && r.native != "int" {
		plain := jen.Qual(codecPackage, "IsPlainJSONString").Call(jen.Id("input").Dot("Raw").Call())
		if nativeRewritesString(r.native) {
			plain = jen.Id("keepStrings").Op("&&").Add(plain)
		}
		g.If(plain).Block(jen.Return(jen.Id("out").Dot("append").Call(jen.Id("input").Dot("Raw").Call())))
	}
	g.List(jen.Id("value"), jen.Err()).Op(":=").Id(responseName(r, "Read")).Call(jen.Id("input"))
	g.If(jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Err()))
	if r.native == "Number" {
		g.Return(jen.Id("out").Dot("append").Call(jen.Index().Byte().Call(jen.Id("value"))))
		return
	}
	if r.native == "int" {
		g.Return(jen.Id("out").Dot("append").Call(jen.Qual("strconv", "AppendInt").Call(jen.Nil(), jen.Int64().Call(jen.Id("value")), jen.Lit(10))))
		return
	}
	emitResponseRepresentation(g, r)
	g.List(jen.Id("raw"), jen.Err()).Op(":=").Qual(codecPackage, "MarshalNoEscape").Call(jen.Id("value"))
	g.If(jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Err()))
	g.Return(jen.Id("out").Dot("append").Call(jen.Id("raw")))
}

func emitCanonicalMap(g *jen.Group, m *mapModel, call func(*ref, jen.Code, jen.Code) *jen.Statement) {
	// encoding/json orders map keys by their decoded Go string. Keep only
	// this dictionary's borrowed slots, never a document-wide value tree.
	g.Id("slots").Op(":=").Make(jen.Map(jen.String()).Qual(safePackage, "Value"))
	g.Var().Id("keys").Index().String()
	g.Err().Op(":=").Id("input").Dot("Members").Call(jen.Func().Params(jen.Id("name").String(), jen.Id("child").Qual(safePackage, "Value")).Error().Block(
		jen.Id("slots").Index(jen.Id("name")).Op("=").Id("child"),
		jen.Id("keys").Op("=").Append(jen.Id("keys"), jen.Id("name")), jen.Return(jen.Nil()),
	))
	g.If(jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Err()))
	g.Qual("sort", "Strings").Call(jen.Id("keys"))
	emitLiteral(g, "{")
	g.For(jen.List(jen.Id("index"), jen.Id("name")).Op(":=").Range().Id("keys")).BlockFunc(func(e *jen.Group) {
		e.If(jen.Id("index").Op("!=").Lit(0)).BlockFunc(func(c *jen.Group) { emitLiteral(c, ",") })
		e.List(jen.Id("key"), jen.Err()).Op(":=").Qual(codecPackage, "MarshalNoEscape").Call(jen.Id("name"))
		e.If(jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Err()))
		emitAppend(e, jen.Id("key"))
		emitLiteral(e, ":")
		e.If(jen.Err().Op(":=").Add(call(m.elem, jen.Id("slots").Index(jen.Id("name")), jen.Id("keepStrings"))), jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Err()))
	})
	g.Return(jen.Id("out").Dot("append").Call(jen.Index().Byte().Call(jen.Lit("}"))))
}
