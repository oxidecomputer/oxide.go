package codegen

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

// Emit dependencies first, so unconstrained request types need no method.
// Response decoding remains permissive even for types shared with requests.
func (g *generator) emitValidation() (GeneratedFile, error) {
	var buf bytes.Buffer
	imps := newImportSet()
	var visit func(ir.TypeRef)
	visit = func(t ir.TypeRef) {
		if t.Elem != nil {
			visit(*t.Elem)
		}
		if t.Kind != ir.TypeRefNamed {
			return
		}
		if _, seen := g.validators[t.Named]; seen {
			return
		}
		d := g.defs[t.Named]
		if d == nil || d.Kind == ir.TypeDefRawJSON || needsTypeAlias(d.BaseType) {
			return
		}
		g.validators[t.Named] = true // Break recursive references.
		visit(d.BaseType)
		if d.UUIDAlternative != "" {
			visit(ir.TypeRef{Kind: ir.TypeRefNamed, Named: d.UUIDAlternative})
		}
		for _, f := range d.Fields {
			visit(f.Type)
		}
		if d.Union != nil {
			for _, v := range d.Union.Variants {
				if v.ValueType != nil {
					visit(*v.ValueType)
				}
				for _, f := range v.Fields {
					visit(f.Type)
				}
			}
		}
		e := validationEmitter{generator: g, imps: imps, name: d.GoName}
		checks := e.schema(d)
		g.validators[t.Named] = checks != ""
		if checks != "" {
			for _, f := range d.Fields {
				if f.GoName == "Validate" {
					imps.err = fmt.Errorf("%s.Validate conflicts with validation method", d.GoName)
				}
			}
			e.method(&buf, checks)
		}
	}
	for _, op := range g.spec.Operations {
		for _, p := range op.Params {
			visit(p.Type)
		}
		visit(op.Body.Type)
	}
	return g.formatTypesFile("validation_gen.go", imps, buf.Bytes())
}

type validationEmitter struct {
	*generator
	imps     *importSet
	name     string
	patterns []string
	client   bool
}

func (e *validationEmitter) method(buf *bytes.Buffer, checks string) {
	for i, p := range e.patterns {
		fmt.Fprintf(buf, "var validate%sPattern%d = regexp.MustCompile(%q)\n\n", e.name, i, p)
	}
	fmt.Fprintf(buf, "// Validate checks the OpenAPI request constraints for [%[1]s].\nfunc (v %[1]s) Validate() error {\n%[2]sreturn nil\n}\n\n", e.name, checks)
}

func (g *generator) emitParamsValidation(buf *bytes.Buffer, op *ir.Operation, imps *importSet) {
	e := validationEmitter{generator: g, imps: imps, name: op.ParamsTypeName, client: true}
	var checks string
	for _, p := range op.Params {
		x := "v." + p.GoName
		if p.Required && p.Type.Primitive == ir.PrimString && !g.validators[p.Type.Named] {
			checks += e.reject(x+` == ""`, p.GoName+" is required")
		}
		code := e.value(p.Type, x, p.GoName, p.Pointer, 0)
		if p.OmitEmpty && code != "" {
			code = "if " + x + " != \"\" {\n" + code + "}\n"
		}
		checks += code
	}
	if op.Body.Required {
		checks += e.reject("v.Body == nil", "Body is required")
	}
	x := "v.Body"
	if op.Body.Pointer && op.Body.Type.Kind != ir.TypeRefNamed {
		x = "(*v.Body)"
	}
	body := e.value(op.Body.Type, x, "Body", false, 0)
	if !op.Body.Required && body != "" {
		body = "if v.Body != nil {\n" + body + "}\n"
	}
	checks += body
	e.method(buf, checks)
}

func (e *validationEmitter) schema(d *ir.TypeDef) string {
	if d.UUIDAlternative != "" {
		if !e.validators[d.UUIDAlternative] {
			return ""
		}
		e.imps.add("uuid")
		return fmt.Sprintf("if _, err := uuid.Parse(string(v)); len(v) != 36 || err != nil {return %s(v).Validate()}\n", e.defs[d.UUIDAlternative].GoName)
	}
	if d.Union != nil {
		var cases string
		for _, v := range d.Union.Variants {
			cases += "case " + v.GoName + ":\n" + e.fields(v.Fields, "item")
			if v.ValueType != nil {
				cases += e.value(*v.ValueType, "item.Value", "Value", v.ValuePointer, 0)
			}
		}
		binding := ""
		if strings.Contains(cases, "item.") {
			binding = "item := "
		}
		e.imps.add("errors")
		return fmt.Sprintf("switch %sv.value.(type) {\n%sdefault: return errors.New(%q)\n}\n", binding, cases, d.GoName+" requires a known variant")
	}
	checks := e.fields(d.Fields, "v")
	if d.Kind == ir.TypeDefEnum {
		var names []string
		for _, v := range d.EnumValues {
			names = append(names, v.GoName)
		}
		checks += e.enum("v", d.GoName, names)
	}
	return checks + e.value(d.BaseType, "v", d.GoName, false, 0)
}

func (e *validationEmitter) fields(fields []*ir.Field, receiver string) string {
	var checks string
	for _, f := range fields {
		x := receiver + "." + f.GoName
		code := e.value(f.Type, x, f.GoName, f.Pointer, 0)
		if code != "" && !f.Pointer && (!f.Required || f.Nullable) {
			code = "if " + x + " != nil {\n" + code + "}\n"
		}
		checks += code
	}
	return checks
}

func (e *validationEmitter) reject(condition, message string) string {
	e.imps.add("errors")
	return fmt.Sprintf("if %s {return errors.New(%q)}\n", condition, message)
}

func (e *validationEmitter) enum(x, label string, values []string) string {
	e.imps.add("errors")
	return fmt.Sprintf("switch %s {\ncase %s:\ndefault: return errors.New(%q)\n}\n", x, strings.Join(values, ", "), label+" is not a recognized value")
}

func (e *validationEmitter) value(t ir.TypeRef, x, label string, pointer bool, depth int) string {
	if t.Kind == ir.TypeRefNamed && e.validators[t.Named] {
		e.imps.add("fmt")
		code := fmt.Sprintf("if err := %s.Validate(); err != nil {return fmt.Errorf(%q,err)}\n", x, label+": %w")
		if pointer {
			return "if " + x + " != nil {\n" + code + "}\n"
		}
		return code
	}
	if pointer {
		code := e.value(t, "(*"+x+")", label, false, depth)
		if code == "" {
			return ""
		}
		return "if " + x + " != nil {\n" + code + "}\n"
	}
	if t.Kind == ir.TypeRefNamed {
		if d := e.defs[t.Named]; d != nil && needsTypeAlias(d.BaseType) {
			t = d.BaseType
		} else {
			return ""
		}
	}
	if t.Kind == ir.TypeRefArray || t.Kind == ir.TypeRefMap {
		return e.collection(t, x, label, depth)
	}
	c := t.Constraints
	var checks string
	if c.Minimum != nil && !(*c.Minimum == 0 && strings.HasPrefix(string(t.Primitive), "uint")) {
		checks += e.reject(fmt.Sprintf("%s < %g", x, *c.Minimum), fmt.Sprintf("%s must be at least %g", label, *c.Minimum))
	}
	if c.Maximum != nil {
		checks += e.reject(fmt.Sprintf("%s > %g", x, *c.Maximum), fmt.Sprintf("%s must be at most %g", label, *c.Maximum))
	}
	switch t.Primitive {
	case ir.PrimIP, ir.PrimIPv4, ir.PrimIPv6:
		method := map[ir.PrimitiveKind]string{ir.PrimIP: "IsValid", ir.PrimIPv4: "Is4", ir.PrimIPv6: "Is6"}[t.Primitive]
		family := map[ir.PrimitiveKind]string{ir.PrimIP: "IP", ir.PrimIPv4: "IPv4", ir.PrimIPv6: "IPv6"}[t.Primitive]
		checks += e.reject("!"+x+"."+method+"() || "+x+`.Zone() != ""`, label+" must be a valid "+family+" address")
	}
	if t.ExternalType == "netip.Prefix" {
		checks += e.reject("!"+x+".IsValid()", label+" must be a valid IP prefix")
	}
	text := "string(" + x + ")"
	if t.Primitive != ir.PrimString {
		text = x + ".String()"
	}
	if c.MinLength != nil && *c.MinLength > 0 || c.MaxLength != nil {
		e.imps.add("unicode/utf8")
		checks += e.length("utf8.RuneCountInString("+text+")", label, "characters", c.MinLength, c.MaxLength)
	}
	for i, p := range []string{c.Pattern, c.ExcludePattern} {
		if p == "" {
			continue
		}
		e.imps.add("regexp")
		cond := fmt.Sprintf("validate%sPattern%d.MatchString(%s)", e.name, len(e.patterns), text)
		e.patterns = append(e.patterns, p)
		if i == 0 {
			cond = "!" + cond
		}
		checks += e.reject(cond, label+" has an invalid format")
	}
	if c.URI {
		e.imps.add("net/url")
		checks += e.reject("u,err := url.Parse("+text+"); err != nil || !u.IsAbs()", label+" must be an absolute URI")
	}
	if len(c.Enum) > 0 {
		var values []string
		for _, v := range c.Enum {
			if t.Primitive == ir.PrimString {
				v = strconv.Quote(v)
			}
			values = append(values, v)
		}
		checks += e.enum(x, label, values)
	}
	return checks
}

func (e *validationEmitter) length(expr, label, unit string, min, max *int) string {
	var checks string
	units := func(n int) string {
		if n == 1 {
			return strings.TrimSuffix(unit, "s")
		}
		return unit
	}
	if min != nil && *min > 0 {
		checks += e.reject(fmt.Sprintf("%s < %d", expr, *min), fmt.Sprintf("%s must contain at least %d %s", label, *min, units(*min)))
	}
	if max != nil {
		checks += e.reject(fmt.Sprintf("%s > %d", expr, *max), fmt.Sprintf("%s must contain at most %d %s", label, *max, units(*max)))
	}
	return checks
}

func (e *validationEmitter) collection(t ir.TypeRef, x, label string, depth int) string {
	c := t.Constraints
	checks := e.length("len("+x+")", label, "items", c.MinItems, c.MaxItems)
	if c.UniqueItems {
		typ := e.goTypeIn(*t.Elem, e.imps, e.client)
		checks += fmt.Sprintf("{seen:=make(map[%s]bool,len(%s))\nfor _,entry:=range %s {\n%sseen[entry]=true\n}\n}\n", typ, x, x, e.reject("seen[entry]", label+" must contain unique items"))
	}
	index := "i" + strconv.Itoa(depth)
	inner := e.value(*t.Elem, x+"["+index+"]", "item", t.ElemNullable && !t.Elem.IsReferenceType(), depth+1)
	if inner != "" {
		e.imps.add("fmt")
		loop := "for " + index + " := range " + x
		if t.Kind == ir.TypeRefMap {
			e.imps.add("slices")
			e.imps.add("maps")
			loop = "for _, " + index + " := range slices.Sorted(maps.Keys(" + x + "))"
		}
		call := "func() error {\n" + inner + "return nil\n}()"
		if t.Elem.Kind == ir.TypeRefNamed && e.validators[t.Elem.Named] && !t.ElemNullable {
			call = x + "[" + index + "].Validate()"
		}
		checks += fmt.Sprintf("%s {\nif err:=%s;err!=nil{return fmt.Errorf(%q,%s,err)}\n}\n", loop, call, label+"[%v]: %w", index)
	}
	return checks
}
