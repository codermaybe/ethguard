package main

import "github.com/dave/jennifer/jen"

// Constraints live in the shared response reader. This layer only assigns
// public Go types and applies the already-reviewed representation policy.
func emitTypedResponseScalar(f *jen.File, r *ref) {
	f.Func().Id(r.parser).Params(valueParameter(), keepStringsParameter()).Params(typeCode(r), jen.Error()).BlockFunc(func(g *jen.Group) {
		g.List(jen.Id("value"), jen.Err()).Op(":=").Qual(responsePackage, responseName(r, "Read")).Call(jen.Id("input"))
		g.If(jen.Err().Op("!=").Nil()).Block(jen.Var().Id("zero").Add(typeCode(r)), jen.Return(jen.Id("zero"), jen.Err()))
		if nativeRewritesString(r.native) {
			g.If(jen.Op("!").Id("keepStrings")).BlockFunc(func(n *jen.Group) {
				if r.native == "Address" {
					n.Id("value").Op("=").Qual("strings", "ToLower").Call(jen.Id("value"))
				} else {
					n.If(jen.Len(jen.Id("value")).Op("==").Lit(4).Op("&&").Id("value").Index(jen.Lit(2)).Op("==").Lit(byte('0'))).Block(jen.Id("value").Op("=").Lit("0x").Op("+").Id("value").Index(jen.Lit(3), jen.Empty()))
				}
			})
		}
		if r.native == "bool" || r.native == "int" {
			g.Return(jen.Id("value"), jen.Nil())
		} else {
			g.Return(typeCode(r).Call(jen.Id("value")), jen.Nil())
		}
	})
}

func emitTypedResponseUnion(g *jen.Group, u *unionModel) {
	g.Comment("Routing proves only which branch could match. Its parser still validates every field and owns the returned values.")
	g.Id("selected").Op(":=").Qual(responsePackage, "Route"+u.name).Call(jen.Id("input"))
	g.If(jen.Id("selected").Op("<").Lit(0)).Block(
		jen.Var().Err().Error(),
		jen.List(jen.Id("selected"), jen.Err()).Op("=").Qual(responsePackage, "Select"+u.name).Call(jen.Id("input"), jen.False()),
		jen.If(jen.Err().Op("!=").Nil()).Block(jen.Return(jen.Id("out"), jen.Err())),
	)
	keep := jen.Id("keepStrings")
	if len(u.branches) > 1 && !u.stableRepresentation {
		keep = jen.True()
	}
	g.Switch(jen.Id("selected")).BlockFunc(func(s *jen.Group) {
		if u.nullable {
			s.Case(jen.Lit(-1)).Block(jen.Return(jen.Id("out"), jen.Nil()))
		}
		for i, branch := range u.branches {
			s.Case(jen.Lit(i)).Block(
				jen.List(jen.Id("value"), jen.Err()).Op(":=").Id(branch.ref.parser).Call(jen.Id("input"), keep),
				jen.If(jen.Err().Op("!=").Nil()).Block(
					jen.Comment("Only failures repeat selection, preserving the union's existing diagnostics."),
					jen.If(jen.List(jen.Id("_"), jen.Id("selectionErr")).Op(":=").Qual(responsePackage, "Select"+u.name).Call(jen.Id("input"), jen.False()), jen.Id("selectionErr").Op("!=").Nil()).Block(jen.Return(jen.Id("out"), jen.Id("selectionErr"))),
					jen.Return(jen.Id("out"), jen.Err()),
				),
				jen.Id("out").Dot(branch.goName).Op("=").Op("&").Id("value"),
				jen.Return(jen.Id("out"), jen.Nil()),
			)
		}
	})
	g.Return(jen.Id("out"), errorf(u.name+": invalid selected response branch"))
}
