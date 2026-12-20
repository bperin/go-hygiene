package archmap

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/bperin/go-hygiene/internal/constants"
)

func collectPackages(absRepo, modPath string, skipDirs []string) (map[string]*pkgWork, error) {
	skipper := constants.NewDirSkipper(skipDirs)
	skipSuffixes := constants.SkipSuffixes()
	fset := token.NewFileSet()
	pkgs := make(map[string]*pkgWork)

	err := filepath.WalkDir(absRepo, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return visitDir(absRepo, p, d.Name(), skipper)
		}
		if !eligibleFile(d.Name(), skipSuffixes) {
			return nil
		}
		fi, parseErr := parseSourceFile(absRepo, p, modPath, fset)
		if parseErr != nil {
			return parseErr
		}
		addFileToPackage(pkgs, fi)
		return nil
	})
	return pkgs, err
}

func visitDir(absRepo, full, name string, skipper constants.DirSkipper) error {
	if full == absRepo {
		return nil
	}
	rel, err := filepath.Rel(absRepo, full)
	if err != nil {
		return err
	}
	if skipper.Skip(filepath.ToSlash(rel), name) {
		return filepath.SkipDir
	}
	return nil
}

func eligibleFile(name string, skipSuffixes []string) bool {
	if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
		return false
	}
	if strings.HasPrefix(name, "mocks_") {
		return false
	}
	for _, sfx := range skipSuffixes {
		if strings.HasSuffix(name, sfx) {
			return false
		}
	}
	return true
}

func parseSourceFile(absRepo, full, modPath string, fset *token.FileSet) (*fileInfo, error) {
	src, err := os.ReadFile(full)
	if err != nil {
		return nil, err
	}
	relPath, err := filepath.Rel(absRepo, full)
	if err != nil {
		return nil, err
	}
	rel := filepath.ToSlash(relPath)
	pkgRel := path.Dir(rel)
	if pkgRel == "" {
		pkgRel = "."
	}
	astFile, err := parser.ParseFile(fset, full, src, 0)
	if err != nil {
		return nil, fmt.Errorf("archmap: parse %s: %w", rel, err)
	}
	fi := &fileInfo{
		rel:     rel,
		pkgRel:  pkgRel,
		pkgName: astFile.Name.Name,
		loc:     countLines(src),
		astFile: astFile,
		imports: make(map[string]string),
		rawImps: extractInternalImports(astFile, modPath),
	}
	fi.decls, fi.funcs, fi.types = extractDecls(astFile, rel)
	return fi, nil
}

func countLines(src []byte) int {
	if len(src) == 0 {
		return 0
	}
	n := 0
	for _, b := range src {
		if b == '\n' {
			n++
		}
	}
	if src[len(src)-1] != '\n' {
		n++
	}
	return n
}

func extractInternalImports(f *ast.File, modPath string) []rawImport {
	var out []rawImport
	for _, spec := range f.Imports {
		impPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		pkgRel, ok := internalRelPath(impPath, modPath)
		if !ok {
			continue
		}
		ri := rawImport{pkgRel: pkgRel}
		if spec.Name != nil {
			if spec.Name.Name == "_" || spec.Name.Name == "." {
				ri.ignored = true
			} else {
				ri.alias = spec.Name.Name
			}
		}
		out = append(out, ri)
	}
	return out
}

func internalRelPath(impPath, modPath string) (string, bool) {
	if impPath == modPath {
		return ".", true
	}
	prefix := modPath + "/"
	if strings.HasPrefix(impPath, prefix) {
		return strings.TrimPrefix(impPath, prefix), true
	}
	return "", false
}

func extractDecls(f *ast.File, fileRel string) ([]declInfo, int, int) {
	var decls []declInfo
	funcs, types := 0, 0
	for _, d := range f.Decls {
		switch x := d.(type) {
		case *ast.FuncDecl:
			if info, ok := funcDeclInfo(x, fileRel); ok {
				funcs++
				decls = append(decls, info)
			}
		case *ast.GenDecl:
			typeDecls := typeDeclInfos(x, fileRel)
			types += len(typeDecls)
			decls = append(decls, typeDecls...)
		}
	}
	return decls, funcs, types
}

func funcDeclInfo(x *ast.FuncDecl, fileRel string) (declInfo, bool) {
	if x.Name == nil || x.Name.Name == "_" || x.Name.Name == "init" {
		return declInfo{}, false
	}
	recv := receiverTypeName(x)
	key := x.Name.Name
	if recv != "" {
		key = recv + "." + x.Name.Name
	}
	return declInfo{
		key:      key,
		name:     x.Name.Name,
		exported: x.Name.IsExported(),
		fileRel:  fileRel,
		node:     x,
		recvType: recv,
	}, true
}

func typeDeclInfos(x *ast.GenDecl, fileRel string) []declInfo {
	if x.Tok != token.TYPE {
		return nil
	}
	var out []declInfo
	for _, spec := range x.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok || ts.Name == nil || ts.Name.Name == "_" {
			continue
		}
		out = append(out, declInfo{
			key:      ts.Name.Name,
			name:     ts.Name.Name,
			isType:   true,
			exported: ts.Name.IsExported(),
			fileRel:  fileRel,
			node:     ts,
		})
	}
	return out
}

func receiverTypeName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return ""
	}
	switch t := fn.Recv.List[0].Type.(type) {
	case *ast.StarExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	case *ast.Ident:
		return t.Name
	}
	return ""
}
