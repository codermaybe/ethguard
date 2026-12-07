package main

import "github.com/dave/jennifer/jen"

// Constraints live in the shared response reader. This layer only assigns
// public Go types and applies the already-reviewed representation policy.
func emitTypedResponseScalar(f *jen.File, r *ref, pkg string) {
	f.Func().Id(r.parser).Params(valueParameter(), keepStringsParameter()).Params(qualifiedTypeCode(r, pkg), jen.Error()).BlockFunc(func(g *jen.Group) {
		g.List(jen.Id("value"), jen.Err()).Op(":=").Qual(responsePackage, responseName(r, "Read")).Call(jen.Id("input"))
		g.If(jen.Err().Op("!=").Nil()).Block(jen.Var().Id("zero").Add(qualifiedTypeCode(r, pkg)), jen.Return(jen.Id("zero"), jen.Err()))
		emitResponseRepresentation(g, r)
		if r.native == "bool" || r.native == "int" {
			g.Return(jen.Id("value"), jen.Nil())
		} else {
			g.Return(qualifiedTypeCode(r, pkg).Call(jen.Id("value")), jen.Nil())
		}
	})
}

func emitTypedResponseUnion(g *jen.Group, u *unionModel) {
	emitTypedResponseUnionMode(g, u, false)
}

func emitTypedResponseUnionMode(g *jen.Group, u *unionModel, allowUnknown bool) {
	g.Comment("Routing proves only which branch could match. Its parser still validates every field and owns the returned values.")
	g.Id("selected").Op(":=").Qual(responsePackage, "Route"+u.name).Call(jen.Id("input"))
	g.If(jen.Id("selected").Op("<").Lit(0)).Block(
		jen.Var().Err().Error(),
		jen.List(jen.Id("selected"), jen.Err()).Op("=").Qual(responsePackage, "Select"+u.name).Call(jen.Id("input"), jen.Lit(allowUnknown)),
		jen.If(jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Id("out"), jen.Err())),
	)
	keep := responseUnionKeep(u)
	g.Switch(jen.Id("selected")).BlockFunc(func(s *jen.Group) {
		if u.nullable {
			s.Case(jen.Lit(-1)).Block(jen.Return(jen.Id("out"), jen.Nil()))
		}
		for i, branch := range u.branches {
			s.Case(jen.Lit(i)).Block(
				jen.List(jen.Id("value"), jen.Err()).Op(":=").Id(branch.ref.parser).Call(jen.Id("input"), keep),
				jen.If(jen.Err().Op("!=").Nil()).Block(
					jen.Comment("Only failures repeat selection, preserving the union's existing diagnostics."),
					jen.If(jen.List(jen.Id("_"), jen.Id("selectionErr")).Op(":=").Qual(responsePackage, "Select"+u.name).Call(jen.Id("input"), jen.Lit(allowUnknown)), jen.Id("selectionErr").Op("!=").Nil()).Block(jen.Return(jen.Id("out"), jen.Id("selectionErr"))),
					jen.Return(jen.Id("out"), jen.Err()),
				),
				jen.Id("out").Dot(branch.goName).Op("=").Op("&").Id("value"),
				jen.Return(jen.Id("out"), jen.Nil()),
			)
		}
	})
	g.Return(jen.Id("out"), errorf(u.name+": invalid selected response branch"))
}

// Typed construction and canonical writers compile the same representation
// decision. The scalar reader has already enforced every input constraint.
func emitResponseRepresentation(g *jen.Group, r *ref) {
	if !nativeRewritesString(r.native) {
		return
	}
	g.If(jen.Op("!").Id("keepStrings")).BlockFunc(func(n *jen.Group) {
		if r.native == "Address" {
			n.Id("value").Op("=").Qual("strings", "ToLower").Call(jen.Id("value"))
		} else {
			n.If(jen.Len(jen.Id("value")).Op("==").Lit(4).Op("&&").Id("value").Index(jen.Lit(2)).Op("==").Lit(byte('0'))).Block(jen.Id("value").Op("=").Lit("0x").Op("+").Id("value").Index(jen.Lit(3), jen.Empty()))
		}
	})
}

func responseUnionKeep(u *unionModel) *jen.Statement {
	if len(u.branches) > 1 && !u.stableRepresentation {
		return jen.True()
	}
	return jen.Id("keepStrings")
}

func responseStrictSpan(r *ref) bool {
	return r.pattern != "" && nativeForPattern(r.pattern) == r.native &&
		!r.hasConst && !r.hasEnum && r.minimum == nil && r.maximum == nil &&
		(sharedStrictValidator(r.pattern) != "" || fixedLowerHexPatternDigits(r.pattern) != 0)
}

func emitTypedResponseObject(g *jen.Group, obj *objectModel, allowUnknown bool) {
	g.List(jen.Id("slots"), jen.Err()).Op(":=").Qual(responsePackage, "Read"+obj.name).Call(jen.Id("input"), jen.Lit(allowUnknown))
	g.If(jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Id("out"), jen.Err()))
	for _, field := range obj.fields {
		raw := jen.Id("slots").Dot(field.goName)
		g.If(raw.Clone().Dot("Kind").Call().Op("!=").Lit(0)).BlockFunc(func(present *jen.Group) {
			present.List(jen.Id("value"), jen.Err()).Op(":=").Id(field.ref.parser).Call(raw, jen.Id("keepStrings"))
			present.If(jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Id("out"), jen.Err()))
			value := jen.Id("value")
			if !field.req {
				value = jen.Op("&").Id("value")
			}
			present.Id("out").Dot(field.goName).Op("=").Add(value)
		})
	}
	g.Return(jen.Id("out"), jen.Nil())
}

func emitTypedResponseValue(f *jen.File, r *ref, pkg string) {
	if !r.pointer && r.kind == refScalar {
		emitTypedResponseScalar(f, r, pkg)
		return
	}
	f.Func().Id(r.parser).Params(valueParameter(), keepStringsParameter()).Params(qualifiedTypeCode(r, pkg), jen.Error()).BlockFunc(func(g *jen.Group) {
		if r.pointer {
			g.If(jen.Id("input").Dot("Kind").Call().Op("==").Lit(byte('n'))).Block(jen.Return(jen.Nil(), jen.Nil()))
			g.List(jen.Id("value"), jen.Err()).Op(":=").Id(r.inner.parser).Call(jen.Id("input"), jen.Id("keepStrings"))
			g.If(jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Nil(), jen.Err()))
			g.Return(jen.Op("&").Id("value"), jen.Nil())
			return
		}
		g.Var().Id("out").Add(qualifiedTypeCode(r, pkg))
		if r.kind != refUnion {
			g.If(jen.Id("input").Dot("Kind").Call().Op("==").Lit(0).Op("||").Id("input").Dot("Kind").Call().Op("==").Lit(byte('n'))).Block(jen.Return(jen.Id("out"), errorf(r.path+": expected a non-null value")))
		}
		if r.kind == refArray {
			g.Id("out").Op("=").Make(qualifiedTypeCode(r, pkg), jen.Lit(0))
			g.Err().Op(":=").Id("input").Dot("Elements").Call(jen.Func().Params(jen.Id("i").Int(), jen.Id("row").Qual(safePackage, "Value")).Error().Block(
				jen.List(jen.Id("value"), jen.Err()).Op(":=").Id(r.elem.parser).Call(jen.Id("row"), jen.Id("keepStrings")),
				jen.If(jen.Err().Op("!=").Nil()).Block(jen.Return(errorf(r.path+"[%d]: %w", jen.Id("i"), jen.Err()))),
				jen.Id("out").Op("=").Append(jen.Id("out"), jen.Id("value")), jen.Return(jen.Nil()),
			))
			g.If(jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Id("out"), jen.Err()))
		} else {
			g.List(jen.Id("value"), jen.Err()).Op(":=").Id("parse"+r.typeName).Call(jen.Id("input"), jen.Id("keepStrings"))
			g.If(jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Id("out"), jen.Err()))
			g.Id("out").Op("=").Id("value")
		}
		emitValueAssertions(g, r, jen.String().Call(jen.Id("out")), func(err jen.Code) *jen.Statement { return jen.Return(jen.Id("out"), err) })
		g.Return(jen.Id("out"), jen.Nil())
	})
}
