package scan

import (
	"go/ast"
	"go/token"
	"regexp"
	"strconv"
	"strings"

	"github.com/bperin/go-hygiene/internal/constants"
)

type fileContext struct {
	rel         string
	kind        string
	modPath     string
	inConfig    bool
	inConsts    bool
	inCmd       bool
	inSQLC      bool
	allowRawSQL bool
	allowConst  bool
	fset        *token.FileSet
	file        *ast.File
}

var sqlLiteralPattern = regexp.MustCompile(`(?is)\b(SELECT\s+.+\s+FROM|INSERT\s+INTO|UPDATE\s+[a-z_][a-z0-9_]*\s+SET|DELETE\s+FROM)\b`)

func evaluateFile(ctx fileContext) []Finding {
	dbMethods := constants.DBCallMethods()
	envCalls := constants.EnvCallNames()
	swallowed := constants.SwallowedMethods()
	var findings []Finding

	findings = append(findings, checkMockgenComments(ctx)...)
	findings = append(findings, checkFeatureImportsInfra(ctx)...)
	findings = append(findings, checkTopLevelDecls(ctx)...)
	astAlias := goASTAlias(ctx.file)

	ast.Inspect(ctx.file, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		if f, ok := checkCallNode(ctx, n, dbMethods, envCalls); ok {
			findings = append(findings, f)
		}
		if f, ok := checkSQLLiteral(ctx, n); ok {
			findings = append(findings, f)
		}
		if f, ok := checkSwallowedError(ctx, n, swallowed); ok {
			findings = append(findings, f)
		}
		if f, ok := checkConcreteTypeSwitch(ctx, n, astAlias); ok {
			findings = append(findings, f)
		}
		if f, ok := checkCompiledRegex(ctx, n); ok {
			findings = append(findings, f)
		}
		if f, ok := checkInlineBinaryFixture(ctx, n); ok {
			findings = append(findings, f)
		}
		return true
	})
	return findings
}

func checkMockgenComments(ctx fileContext) []Finding {
	var out []Finding
	for _, group := range ctx.file.Comments {
		for _, c := range group.List {
			if strings.Contains(c.Text, "//go:generate") && strings.Contains(c.Text, "mockgen") {
				out = append(out, Finding{
					Rule:    constants.RuleMockgen,
					Kind:    ctx.kind,
					Path:    ctx.rel,
					Line:    ctx.fset.Position(c.Pos()).Line,
					Message: "mockgen directive",
				})
			}
		}
	}
	return out
}

func checkTopLevelDecls(ctx fileContext) []Finding {
	if ctx.kind != constants.KindProd {
		return nil
	}
	var out []Finding
	for _, decl := range ctx.file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			out = append(out, checkHiddenConst(ctx, d)...)
			out = append(out, checkTypeAliasShims(ctx, d)...)
			out = append(out, checkSOLIDTypeDecls(ctx, d)...)
		case *ast.FuncDecl:
			if f, ok := checkInitFunc(ctx, d); ok {
				out = append(out, f)
			}
			if f, ok := checkWiringSetter(ctx, d); ok {
				out = append(out, f)
			}
		}
	}
	return out
}

func checkTypeAliasShims(ctx fileContext, decl *ast.GenDecl) []Finding {
	if decl.Tok != token.TYPE {
		return nil
	}
	var out []Finding
	for _, spec := range decl.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok || !ts.Assign.IsValid() {
			continue
		}
		out = append(out, Finding{
			Rule:    constants.RuleTypeAliasShim,
			Kind:    ctx.kind,
			Path:    ctx.rel,
			Line:    ctx.fset.Position(ts.Pos()).Line,
			Message: "type alias shim in production code; use the target type directly or a defined type",
		})
	}
	return out
}

func checkHiddenConst(ctx fileContext, decl *ast.GenDecl) []Finding {
	if ctx.inConfig || ctx.inConsts || ctx.allowConst {
		return nil
	}
	if decl.Tok == token.VAR {
		return checkLiteralVars(ctx, decl)
	}
	if decl.Tok != token.CONST || isDomainEnumBlock(decl) {
		return nil
	}
	return []Finding{{
		Rule:    constants.RuleHiddenConst,
		Kind:    ctx.kind,
		Path:    ctx.rel,
		Line:    ctx.fset.Position(decl.Pos()).Line,
		Message: "non-enum const outside config/constants",
	}}
}

func checkLiteralVars(ctx fileContext, decl *ast.GenDecl) []Finding {
	var out []Finding
	for _, spec := range decl.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for _, val := range vs.Values {
			if _, isLit := val.(*ast.BasicLit); !isLit {
				continue
			}
			out = append(out, Finding{
				Rule:    constants.RuleHiddenConst,
				Kind:    ctx.kind,
				Path:    ctx.rel,
				Line:    ctx.fset.Position(vs.Pos()).Line,
				Message: "hardcoded literal var outside config/constants (use config, constants, or defined enum)",
			})
		}
	}
	return out
}

func isDomainEnumBlock(decl *ast.GenDecl) bool {
	if len(decl.Specs) == 0 {
		return false
	}
	first, ok := decl.Specs[0].(*ast.ValueSpec)
	if !ok || first.Type == nil {
		return false
	}
	ident, ok := first.Type.(*ast.Ident)
	if !ok {
		return false
	}
	return !isBuiltinType(ident.Name)
}

func isBuiltinType(name string) bool {
	switch name {
	case "bool", "byte", "rune", "string", "error",
		"int", "int8", "int16", "int32", "int64",
		"uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
		"float32", "float64", "complex64", "complex128":
		return true
	}
	return false
}

func checkInitFunc(ctx fileContext, fn *ast.FuncDecl) (Finding, bool) {
	if fn.Recv == nil && fn.Name.Name == "init" {
		return Finding{
			Rule:    constants.RuleInitFunc,
			Kind:    ctx.kind,
			Path:    ctx.rel,
			Line:    ctx.fset.Position(fn.Pos()).Line,
			Message: "init() function in production code",
		}, true
	}
	return Finding{}, false
}

func checkWiringSetter(ctx fileContext, fn *ast.FuncDecl) (Finding, bool) {
	if fn.Recv == nil || len(fn.Recv.List) == 0 || fn.Body == nil {
		return Finding{}, false
	}
	if !isSetterName(fn.Name.Name) || firstParamIsContext(fn) {
		return Finding{}, false
	}
	recvName := receiverName(fn.Recv.List[0])
	if recvName == "" || !assignsFieldOnReceiver(fn.Body, recvName) {
		return Finding{}, false
	}
	return Finding{
		Rule:    constants.RuleWiringSetter,
		Kind:    ctx.kind,
		Path:    ctx.rel,
		Line:    ctx.fset.Position(fn.Pos()).Line,
		Message: "setter method " + fn.Name.Name + " mutates receiver field; prefer constructor injection",
	}, true
}

func isSetterName(name string) bool {
	return len(name) >= 4 && strings.HasPrefix(name, "Set") && name[3] >= 'A' && name[3] <= 'Z'
}

func firstParamIsContext(fn *ast.FuncDecl) bool {
	if fn.Type.Params == nil || len(fn.Type.Params.List) == 0 {
		return false
	}
	sel, ok := fn.Type.Params.List[0].Type.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "context" && sel.Sel.Name == "Context"
}

func receiverName(field *ast.Field) string {
	if len(field.Names) == 0 {
		return ""
	}
	return field.Names[0].Name
}

func assignsFieldOnReceiver(body *ast.BlockStmt, recvName string) bool {
	for _, stmt := range body.List {
		assign, ok := stmt.(*ast.AssignStmt)
		if !ok || len(assign.Lhs) == 0 {
			continue
		}
		sel, ok := assign.Lhs[0].(*ast.SelectorExpr)
		if !ok {
			continue
		}
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == recvName {
			return true
		}
	}
	return false
}

func checkCallNode(ctx fileContext, n ast.Node, dbMethods, envCalls map[string]bool) (Finding, bool) {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return Finding{}, false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return Finding{}, false
	}
	if f, hit := checkEnvCall(ctx, sel, envCalls); hit {
		return f, true
	}
	if f, hit := checkCtxBackground(ctx, sel); hit {
		return f, true
	}
	return checkDBCall(ctx, call, sel, dbMethods)
}

func checkEnvCall(ctx fileContext, sel *ast.SelectorExpr, envCalls map[string]bool) (Finding, bool) {
	if ctx.kind != constants.KindProd || ctx.inConfig {
		return Finding{}, false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || id.Name != "os" || !envCalls[sel.Sel.Name] {
		return Finding{}, false
	}
	return Finding{
		Rule:    constants.RuleEnvOutsideConfig,
		Kind:    ctx.kind,
		Path:    ctx.rel,
		Line:    ctx.fset.Position(sel.Pos()).Line,
		Message: "os." + sel.Sel.Name + " called outside config package",
	}, true
}

func checkCtxBackground(ctx fileContext, sel *ast.SelectorExpr) (Finding, bool) {
	if ctx.kind != constants.KindProd || ctx.inCmd {
		return Finding{}, false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || id.Name != "context" || (sel.Sel.Name != "Background" && sel.Sel.Name != "TODO") {
		return Finding{}, false
	}
	return Finding{
		Rule:    constants.RuleCtxBackground,
		Kind:    ctx.kind,
		Path:    ctx.rel,
		Line:    ctx.fset.Position(sel.Pos()).Line,
		Message: "context." + sel.Sel.Name + "() outside cmd/",
	}, true
}

func checkDBCall(ctx fileContext, call *ast.CallExpr, sel *ast.SelectorExpr, dbMethods map[string]bool) (Finding, bool) {
	if ctx.inSQLC || ctx.allowRawSQL || !dbMethods[sel.Sel.Name] || len(call.Args) == 0 {
		return Finding{}, false
	}
	if isURLOrExecReceiver(sel.X) || isSessionProtocolCall(call) {
		return Finding{}, false
	}
	return Finding{
		Rule:    constants.RuleRawSQL,
		Kind:    ctx.kind,
		Path:    ctx.rel,
		Line:    ctx.fset.Position(call.Pos()).Line,
		Message: "direct DB call ." + sel.Sel.Name + "()",
	}, true
}

func isSessionProtocolCall(call *ast.CallExpr) bool {
	if len(call.Args) >= 1 && isSessionProtocolExpr(call.Args[0]) {
		return true
	}
	if len(call.Args) >= 2 && isSessionProtocolExpr(call.Args[1]) {
		return true
	}
	return false
}

func isSessionProtocolExpr(expr ast.Expr) bool {
	for {
		switch e := expr.(type) {
		case *ast.BinaryExpr:
			if e.Op != token.ADD {
				return false
			}
			expr = e.X
		case *ast.BasicLit:
			if e.Kind != token.STRING {
				return false
			}
			val, err := strconv.Unquote(e.Value)
			if err != nil {
				return false
			}
			upper := strings.ToUpper(strings.TrimLeft(val, " \t\n\r"))
			return strings.HasPrefix(upper, "LISTEN ") || strings.HasPrefix(upper, "UNLISTEN ")
		default:
			return false
		}
	}
}

func isURLOrExecReceiver(expr ast.Expr) bool {
	if sel, ok := expr.(*ast.SelectorExpr); ok && sel.Sel.Name == "URL" {
		return true
	}
	if id, ok := expr.(*ast.Ident); ok && id.Name == "exec" {
		return true
	}
	return false
}

func checkSQLLiteral(ctx fileContext, n ast.Node) (Finding, bool) {
	if ctx.inSQLC || ctx.allowRawSQL {
		return Finding{}, false
	}
	lit, ok := n.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return Finding{}, false
	}
	val, err := strconv.Unquote(lit.Value)
	if err != nil || !sqlLiteralPattern.MatchString(val) {
		return Finding{}, false
	}
	return Finding{
		Rule:    constants.RuleRawSQL,
		Kind:    ctx.kind,
		Path:    ctx.rel,
		Line:    ctx.fset.Position(lit.Pos()).Line,
		Message: "inline SQL string literal",
	}, true
}

func checkSwallowedError(ctx fileContext, n ast.Node, swallowed map[string]bool) (Finding, bool) {
	if ctx.kind != constants.KindProd {
		return Finding{}, false
	}
	assign, ok := n.(*ast.AssignStmt)
	if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
		return Finding{}, false
	}
	blank, ok := assign.Lhs[0].(*ast.Ident)
	if !ok || blank.Name != "_" {
		return Finding{}, false
	}
	call, ok := assign.Rhs[0].(*ast.CallExpr)
	if !ok {
		return Finding{}, false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !swallowed[sel.Sel.Name] {
		return Finding{}, false
	}
	return Finding{
		Rule:    constants.RuleSwallowedError,
		Kind:    ctx.kind,
		Path:    ctx.rel,
		Line:    ctx.fset.Position(assign.Pos()).Line,
		Message: "discarded error from ." + sel.Sel.Name + "()",
	}, true
}

func checkCompiledRegex(ctx fileContext, n ast.Node) (Finding, bool) {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return Finding{}, false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return Finding{}, false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || id.Name != "regexp" {
		return Finding{}, false
	}
	if sel.Sel.Name != "MustCompile" && sel.Sel.Name != "Compile" {
		return Finding{}, false
	}
	return Finding{
		Rule:    constants.RuleCompiledRegex,
		Kind:    ctx.kind,
		Path:    ctx.rel,
		Line:    ctx.fset.Position(call.Pos()).Line,
		Message: "regexp." + sel.Sel.Name + "() call (warning-only; pass --fail-regex to block)",
	}, true
}

func checkInlineBinaryFixture(ctx fileContext, n ast.Node) (Finding, bool) {
	if ctx.kind != constants.KindTest {
		return Finding{}, false
	}
	if comp, ok := n.(*ast.CompositeLit); ok {
		if isByteSliceType(comp.Type) && countIntLiterals(comp.Elts) >= constants.DecisionsBinaryByteThreshold {
			return Finding{
				Rule:    constants.RuleInlineBinaryFixture,
				Kind:    ctx.kind,
				Path:    ctx.rel,
				Line:    ctx.fset.Position(comp.Pos()).Line,
				Message: "inline []byte binary fixture in test; move to testdata/ and load with //go:embed",
			}, true
		}
		return Finding{}, false
	}
	lit, ok := n.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return Finding{}, false
	}
	if !isInlineBinaryString(lit.Value) {
		return Finding{}, false
	}
	return Finding{
		Rule:    constants.RuleInlineBinaryFixture,
		Kind:    ctx.kind,
		Path:    ctx.rel,
		Line:    ctx.fset.Position(lit.Pos()).Line,
		Message: "inline binary/PDF fixture string in test; move to testdata/ and load with //go:embed",
	}, true
}

func isByteSliceType(expr ast.Expr) bool {
	arr, ok := expr.(*ast.ArrayType)
	if !ok || arr.Len != nil {
		return false
	}
	id, ok := arr.Elt.(*ast.Ident)
	return ok && id.Name == "byte"
}

func countIntLiterals(elts []ast.Expr) int {
	n := 0
	for _, e := range elts {
		if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.INT {
			n++
		}
	}
	return n
}

func isInlineBinaryString(raw string) bool {
	if strings.Contains(raw, `\x89PNG`) {
		return true
	}
	val, err := strconv.Unquote(raw)
	if err != nil {
		return false
	}
	if strings.HasPrefix(val, "\x89PNG") {
		return true
	}
	return containsPDFMarker(val)
}

func containsPDFMarker(s string) bool {
	if strings.Contains(s, "startxref") || strings.Contains(s, "endobj") {
		return true
	}
	return strings.Contains(s, "xref\n") || strings.Contains(s, "xref ") || strings.TrimSpace(s) == "xref"
}
