package scan

import (
	"fmt"
	"go/ast"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/bperin/go-hygiene/internal/constants"
)

type newFuncInfo struct {
	rel        string
	line       int
	name       string
	resultType string
}

type pkgSOLID struct {
	interfaces map[string]bool
	newFuncs   []newFuncInfo
}

type solidIndex struct {
	pkgs map[string]*pkgSOLID
}

func newSolidIndex() *solidIndex {
	return &solidIndex{pkgs: make(map[string]*pkgSOLID)}
}

func (idx *solidIndex) pkg(rel string) *pkgSOLID {
	dir := path.Dir(rel)
	if dir == "" {
		dir = "."
	}
	p, ok := idx.pkgs[dir]
	if !ok {
		p = &pkgSOLID{interfaces: make(map[string]bool)}
		idx.pkgs[dir] = p
	}
	return p
}

func (idx *solidIndex) recordFile(ctx fileContext) {
	if ctx.kind != constants.KindProd {
		return
	}
	p := idx.pkg(ctx.rel)
	for _, decl := range ctx.file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			recordInterfaces(p, d)
		case *ast.FuncDecl:
			if info, ok := extractNewFuncInfo(ctx, d); ok {
				p.newFuncs = append(p.newFuncs, info)
			}
		}
	}
}

func recordInterfaces(p *pkgSOLID, decl *ast.GenDecl) {
	if decl.Tok != token.TYPE {
		return
	}
	for _, spec := range decl.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok || ts.Assign.IsValid() || ts.Name == nil {
			continue
		}
		if _, isIface := ts.Type.(*ast.InterfaceType); isIface {
			p.interfaces[ts.Name.Name] = true
		}
	}
}

func extractNewFuncInfo(ctx fileContext, fn *ast.FuncDecl) (newFuncInfo, bool) {
	if fn.Recv != nil || fn.Name == nil || !isConstructorName(fn.Name.Name) {
		return newFuncInfo{}, false
	}
	retName, ok := constructorResultIdent(fn.Type.Results)
	if !ok {
		return newFuncInfo{}, false
	}
	return newFuncInfo{
		rel:        ctx.rel,
		line:       ctx.fset.Position(fn.Pos()).Line,
		name:       fn.Name.Name,
		resultType: retName,
	}, true
}

func isConstructorName(name string) bool {
	if name == "New" {
		return true
	}
	return len(name) > 3 && strings.HasPrefix(name, "New") && name[3] >= 'A' && name[3] <= 'Z'
}

func flattenResultTypes(results *ast.FieldList) []ast.Expr {
	if results == nil {
		return nil
	}
	var types []ast.Expr
	for _, field := range results.List {
		n := len(field.Names)
		if n == 0 {
			n = 1
		}
		for range n {
			types = append(types, field.Type)
		}
	}
	return types
}

func constructorResultIdent(results *ast.FieldList) (string, bool) {
	types := flattenResultTypes(results)
	switch len(types) {
	case 1:
	case 2:
		if !isErrorIdent(types[1]) {
			return "", false
		}
	default:
		return "", false
	}
	id, ok := types[0].(*ast.Ident)
	if !ok || id.Name == "error" || id.Name == "any" {
		return "", false
	}
	return id.Name, true
}

func isErrorIdent(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == "error"
}

func (idx *solidIndex) producerFindings() []Finding {
	dirs := make([]string, 0, len(idx.pkgs))
	for d := range idx.pkgs {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)

	var out []Finding
	for _, dir := range dirs {
		p := idx.pkgs[dir]
		for _, fn := range p.newFuncs {
			if !p.interfaces[fn.resultType] {
				continue
			}
			out = append(out, Finding{
				Rule:    constants.RuleProducerInterface,
				Kind:    constants.KindProd,
				Path:    fn.rel,
				Line:    fn.line,
				Message: fmt.Sprintf("%s returns interface %s declared in the same package; return a concrete type", fn.name, fn.resultType),
			})
		}
	}
	return out
}

func readModulePath(absRepo string) string {
	data, err := os.ReadFile(filepath.Join(absRepo, "go.mod"))
	if err != nil {
		return ""
	}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		rest, ok := strings.CutPrefix(line, "module ")
		if !ok {
			continue
		}
		mod := strings.TrimSpace(rest)
		if unq, err := strconv.Unquote(mod); err == nil {
			mod = unq
		}
		return mod
	}
	return ""
}

func isInfraAllowedPath(rel string) bool {
	return isCmdEntrypoint(rel) ||
		isUnderDir(rel, "internal/api") ||
		isUnderDir(rel, "internal/infra") ||
		isUnderDir(rel, "internal/config")
}

func checkFeatureImportsInfra(ctx fileContext) []Finding {
	if ctx.kind != constants.KindProd || ctx.modPath == "" || isInfraAllowedPath(ctx.rel) {
		return nil
	}
	infraPrefix := ctx.modPath + "/internal/infra"
	var out []Finding
	for _, spec := range ctx.file.Imports {
		impPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		if impPath != infraPrefix && !strings.HasPrefix(impPath, infraPrefix+"/") {
			continue
		}
		impRel := strings.TrimPrefix(impPath, ctx.modPath+"/")
		out = append(out, Finding{
			Rule:    constants.RuleFeatureImportsInfra,
			Kind:    ctx.kind,
			Path:    ctx.rel,
			Line:    ctx.fset.Position(spec.Pos()).Line,
			Message: "non-composition package imports " + impRel + " directly",
		})
	}
	return out
}

func checkSOLIDTypeDecls(ctx fileContext, decl *ast.GenDecl) []Finding {
	if decl.Tok != token.TYPE {
		return nil
	}
	var out []Finding
	for _, spec := range decl.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok || ts.Assign.IsValid() || ts.Name == nil {
			continue
		}
		if f, hit := checkFatInterface(ctx, ts); hit {
			out = append(out, f)
		}
		if f, hit := checkFatStruct(ctx, ts); hit {
			out = append(out, f)
		}
	}
	return out
}

func checkFatInterface(ctx fileContext, ts *ast.TypeSpec) (Finding, bool) {
	if !ts.Name.IsExported() {
		return Finding{}, false
	}
	iface, ok := ts.Type.(*ast.InterfaceType)
	if !ok || iface.Methods == nil {
		return Finding{}, false
	}
	count := 0
	for _, field := range iface.Methods.List {
		if len(field.Names) > 0 {
			count += len(field.Names)
		}
	}
	if count <= constants.DefaultMaxInterfaceMethods {
		return Finding{}, false
	}
	return Finding{
		Rule:    constants.RuleFatInterface,
		Kind:    ctx.kind,
		Path:    ctx.rel,
		Line:    ctx.fset.Position(ts.Pos()).Line,
		Message: fmt.Sprintf("exported interface %s has %d explicit methods (max %d)", ts.Name.Name, count, constants.DefaultMaxInterfaceMethods),
	}, true
}

func checkFatStruct(ctx fileContext, ts *ast.TypeSpec) (Finding, bool) {
	st, ok := ts.Type.(*ast.StructType)
	if !ok || st.Fields == nil {
		return Finding{}, false
	}
	count := 0
	for _, field := range st.Fields.List {
		if len(field.Names) > 0 {
			count += len(field.Names)
		} else {
			count++
		}
	}
	if count <= constants.DefaultMaxStructFields {
		return Finding{}, false
	}
	return Finding{
		Rule:    constants.RuleFatStruct,
		Kind:    ctx.kind,
		Path:    ctx.rel,
		Line:    ctx.fset.Position(ts.Pos()).Line,
		Message: fmt.Sprintf("struct %s has %d fields (max %d)", ts.Name.Name, count, constants.DefaultMaxStructFields),
	}, true
}

func goASTAlias(f *ast.File) string {
	for _, spec := range f.Imports {
		imp, err := strconv.Unquote(spec.Path.Value)
		if err != nil || imp != "go/ast" {
			continue
		}
		if spec.Name != nil {
			if spec.Name.Name == "_" || spec.Name.Name == "." {
				return ""
			}
			return spec.Name.Name
		}
		return "ast"
	}
	return ""
}

func checkConcreteTypeSwitch(ctx fileContext, n ast.Node, astAlias string) (Finding, bool) {
	if ctx.kind != constants.KindProd {
		return Finding{}, false
	}
	ts, ok := n.(*ast.TypeSwitchStmt)
	if !ok || ts.Body == nil {
		return Finding{}, false
	}
	arms, allAST := countTypeSwitchArms(ts, astAlias)
	if arms < constants.DefaultMaxTypeSwitchArms || allAST {
		return Finding{}, false
	}
	return Finding{
		Rule:    constants.RuleConcreteTypeSwitch,
		Kind:    ctx.kind,
		Path:    ctx.rel,
		Line:    ctx.fset.Position(ts.Pos()).Line,
		Message: fmt.Sprintf("type switch has %d concrete arms (advisory threshold %d)", arms, constants.DefaultMaxTypeSwitchArms),
	}, true
}

func countTypeSwitchArms(ts *ast.TypeSwitchStmt, astAlias string) (int, bool) {
	arms := 0
	allAST := astAlias != ""
	for _, stmt := range ts.Body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok || len(cc.List) == 0 {
			continue
		}
		for _, expr := range cc.List {
			if isNilIdent(expr) {
				continue
			}
			arms++
			if allAST && !isPkgSelectorType(expr, astAlias) {
				allAST = false
			}
		}
	}
	return arms, allAST && arms > 0
}

func isNilIdent(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == "nil"
}

func isPkgSelectorType(expr ast.Expr, pkgAlias string) bool {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkgAlias
}
